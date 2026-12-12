// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package ssh

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"

	xssh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/secrets"
)

// fileSigner signs with a key that stays sealed between signatures: it is
// parsed just before use, and the result dropped right after. x/crypto parses a
// key into ordinary memory, which cannot be wiped reliably (ADR-026).
type fileSigner struct {
	public     xssh.PublicKey
	secret     *secrets.Secret
	algorithms []string
}

var _ xssh.MultiAlgorithmSigner = (*fileSigner)(nil)

func (s *fileSigner) PublicKey() xssh.PublicKey { return s.public }

func (s *fileSigner) Algorithms() []string { return s.algorithms }

func (s *fileSigner) Sign(random io.Reader, data []byte) (*xssh.Signature, error) {
	return s.SignWithAlgorithm(random, data, s.algorithms[0])
}

func (s *fileSigner) SignWithAlgorithm(random io.Reader, data []byte, algorithm string) (signature *xssh.Signature, err error) {
	if algorithm == "" {
		algorithm = s.algorithms[0]
	}
	if !slices.Contains(s.algorithms, algorithm) {
		return nil, fmt.Errorf("sign: the key does not use the algorithm %q", algorithm)
	}
	err = s.secret.Use(func(pem []byte) error {
		raw, parseErr := xssh.ParseRawPrivateKey(pem)
		if parseErr != nil {
			return fmt.Errorf("parse the key: %w", parseErr)
		}
		if k, ok := raw.(*ed25519.PrivateKey); ok {
			defer clear(*k)
		}
		signer, keyErr := xssh.NewSignerFromKey(raw)
		if keyErr != nil {
			return fmt.Errorf("use the key: %w", keyErr)
		}
		algorithmSigner, ok := signer.(xssh.AlgorithmSigner)
		if !ok {
			return errors.New("the key cannot choose an algorithm")
		}
		var signErr error
		signature, signErr = algorithmSigner.SignWithAlgorithm(random, data, algorithm)
		if signErr != nil {
			return fmt.Errorf("sign: %w", signErr)
		}
		return nil
	})
	return signature, err
}

// loadKey reads a private key file into a Secret and keeps only its public half.
func (c *Communicator) loadKey(path string) (*fileSigner, error) {
	unusable := func(err error) error {
		return ErrKeyFile.With("path", path).With("reason", err.Error())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, unusable(err)
	}
	signer := &fileSigner{secret: secrets.NewSecret(data)} // wipes data
	err = signer.secret.Use(func(pem []byte) error {
		parsed, parseErr := xssh.ParsePrivateKey(pem)
		if parseErr != nil {
			return fmt.Errorf("parse: %w", parseErr)
		}
		signer.public = parsed.PublicKey()
		return nil
	})
	if err != nil {
		signer.secret.Destroy()
		if errors.As(err, new(*xssh.PassphraseMissingError)) {
			return nil, unusable(errors.New("it is protected with a passphrase, which vgo does not support yet; " +
				"use a key without one, or leave config.ssh.private_key_path unset and offer the key from an " +
				"SSH agent with config.ssh.keys_only = false"))
		}
		return nil, unusable(err)
	}
	signer.algorithms = c.algorithms(signer.public)
	return signer, nil
}

// algorithms lists how a key may sign.
func (c *Communicator) algorithms(public xssh.PublicKey) []string {
	if public.Type() != xssh.KeyAlgoRSA {
		return []string{public.Type()}
	}
	algorithms := []string{xssh.KeyAlgoRSASHA512, xssh.KeyAlgoRSASHA256}
	if !c.cfg.DisableDeprecatedAlgorithms.V {
		algorithms = append(algorithms, xssh.KeyAlgoRSA) // old guests know no other
	}
	return algorithms
}

// authentication is what one round of connecting logs in with.
type authentication struct {
	methods []xssh.AuthMethod
	signers []*fileSigner
	agent   io.Closer
}

func (a *authentication) close() {
	for _, s := range a.signers {
		s.secret.Destroy()
	}
	if a.agent != nil {
		_ = a.agent.Close() // only read from
	}
}

// authFor loads what info and config.ssh say to log in with: the keys, the
// keys of the SSH agent when keys_only is off, and the password.
func (c *Communicator) authFor(ctx context.Context, info *core.SSHInfo) (auth *authentication, err error) {
	auth = &authentication{}
	defer func() {
		if err != nil {
			auth.close()
			auth = nil
		}
	}()

	var signers []xssh.Signer
	locked := true
	for _, path := range info.PrivateKeyPaths {
		signer, err := c.loadKey(path)
		if err != nil {
			return auth, err
		}
		auth.signers = append(auth.signers, signer)
		signers = append(signers, signer)
		locked = locked && signer.secret.Locked()
	}
	if !locked {
		c.warnOnceLocked("vgo cannot lock memory on this system (see ulimit -l), so private keys are held " +
			"in ordinary memory, which may be swapped out.")
	}
	if !c.cfg.KeysOnly.V {
		if conn := c.dialAgent(ctx); conn != nil {
			auth.agent = conn
			more, err := agent.NewClient(conn).Signers()
			if err != nil {
				c.warnOnceLocked("The SSH agent gave no keys: " + err.Error())
			}
			signers = append(signers, more...)
		}
	}

	if len(signers) > 0 {
		auth.methods = append(auth.methods, xssh.PublicKeys(signers...))
	}
	// The password of the Vagrantfile is already a Go string, which cannot be
	// wiped or moved (ADR-026).
	if password := c.cfg.Password.V; password != "" {
		auth.methods = append(auth.methods, xssh.Password(password))
	}
	return auth, nil
}

// windowsAgentPipe is where the agent of OpenSSH for Windows listens.
const windowsAgentPipe = `\\.\pipe\openssh-ssh-agent`

// dialAgent returns a connection to the user's SSH agent, or nil if there is
// none.
func (c *Communicator) dialAgent(ctx context.Context) io.ReadWriteCloser {
	socket, _ := c.lookupEnv("SSH_AUTH_SOCK")
	if c.goos == "windows" {
		if socket == "" {
			socket = windowsAgentPipe
		}
		// The agent protocol asks and answers in turn, so the pipe can be used
		// as a plain file.
		if f, err := os.OpenFile(socket, os.O_RDWR, 0); err == nil {
			return f
		}
	}
	if socket == "" {
		return nil
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil
	}
	return conn
}

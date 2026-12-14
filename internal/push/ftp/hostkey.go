package ftp

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/platform"
)

// Errors about who the server is, and who the user is to it.
var (
	ErrUnknownHost = apperr.New("push_sftp_unknown_host",
		"vgo cannot tell that %{host} is your server: it is not in known_hosts, so\n"+
			"nothing was sent to it, not even the password.\n\n"+
			"It offered this %{type} key: %{fingerprint}\n\n"+
			"Check that fingerprint with whoever runs the server. If it matches, connect\n"+
			"once with OpenSSH, which asks and stores the key:\n\n  %{connect}\n\n"+
			"Files read: %{files}")
	ErrHostKeyChanged = apperr.New("push_sftp_host_key_changed",
		"THE HOST KEY OF %{host} IS NOT THE ONE IN known_hosts. Someone may be\n"+
			"reading the connection, so nothing was sent.\n\n"+
			"It offered: %{offered}\nKnown at:   %{known}\n\n"+
			"Only if you know the server was given a new key, remove the old one:\n\n  %{remove}")
	ErrHostKeyRevoked = apperr.New("push_sftp_host_key_revoked",
		"The host key of %{host} is marked as revoked in known_hosts, so nothing was sent.")
	ErrKnownHosts    = apperr.New("push_sftp_known_hosts", "Cannot read known_hosts")
	ErrNoCredentials = apperr.New("push_sftp_no_credentials",
		"There is nothing to log in with: set password in the push definition, or put\n"+
			"a key without a passphrase in %{dir}.")
)

// authMethods is the password, or without one the usual keys of the user.
func authMethods(p platform.Platform, password string) ([]ssh.AuthMethod, error) {
	if password != "" {
		answer := func(_, _ string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range questions {
				if !echos[i] {
					answers[i] = password
				}
			}
			return answers, nil
		}
		return []ssh.AuthMethod{ssh.Password(password), ssh.KeyboardInteractive(answer)}, nil
	}
	home, err := p.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find the home directory: %w", err)
	}
	dir := filepath.Join(home, ".ssh")
	var signers []ssh.Signer
	for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
		pem, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		// One that needs a passphrase is passed over.
		if signer, err := ssh.ParsePrivateKey(pem); err == nil {
			signers = append(signers, signer)
		}
	}
	if len(signers) == 0 {
		return nil, ErrNoCredentials.With("dir", dir)
	}
	return []ssh.AuthMethod{ssh.PublicKeys(signers...)}, nil
}

// knownHostsFiles lists the files OpenSSH keeps host keys in that are there.
func knownHostsFiles(p platform.Platform) ([]string, error) {
	home, err := p.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find the home directory: %w", err)
	}
	names := []string{filepath.Join(home, ".ssh", "known_hosts"), filepath.Join(home, ".ssh", "known_hosts2")}
	if p.OS == "windows" {
		if data := p.Getenv("ProgramData"); data != "" {
			names = append(names, filepath.Join(data, "ssh", "ssh_known_hosts"))
		}
	} else {
		names = append(names, "/etc/ssh/ssh_known_hosts")
	}
	var found []string
	for _, name := range names {
		if _, err := os.Stat(name); err == nil {
			found = append(found, name)
		}
	}
	return found, nil
}

// hostKeys checks the key of one server against known_hosts. No server is
// accepted without being there.
type hostKeys struct {
	addr       string
	files      string
	lookup     ssh.HostKeyCallback
	algorithms []string // the types known for the server, nil if none
	known      []knownhosts.KnownKey
	failed     error // why check refused
}

func newHostKeys(p platform.Platform, addr string) (*hostKeys, error) {
	files, err := knownHostsFiles(p)
	if err != nil {
		return nil, err
	}
	lookup, err := knownhosts.New(files...)
	if err != nil {
		return nil, ErrKnownHosts.Wrap(err)
	}
	k := &hostKeys{addr: addr, files: strings.Join(files, ", "), lookup: lookup}
	if k.files == "" {
		home, _ := p.UserHomeDir()
		k.files = "none; " + filepath.Join(home, ".ssh", "known_hosts") + " does not exist"
	}
	// Ask for a key of a type that is known, or the server may offer another
	// one, which would look like a change. A key nobody has shows what is known.
	public, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, fmt.Errorf("make a key to search known_hosts with: %w", err)
	}
	probe, err := ssh.NewPublicKey(public)
	if err != nil {
		return nil, fmt.Errorf("make a key to search known_hosts with: %w", err)
	}
	if wrong, ok := errors.AsType[*knownhosts.KeyError](lookup(addr, &net.TCPAddr{}, probe)); ok {
		k.known = wrong.Want
		for _, want := range wrong.Want {
			if want.Key.Type() == ssh.KeyAlgoRSA {
				k.algorithms = append(k.algorithms, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
			}
			k.algorithms = append(k.algorithms, want.Key.Type())
		}
	}
	return k, nil
}

func (k *hostKeys) check(hostname string, remote net.Addr, key ssh.PublicKey) error {
	err := k.lookup(hostname, remote, key)
	if err == nil {
		return nil
	}
	offered := key.Type() + " " + ssh.FingerprintSHA256(key)
	if wrong, ok := errors.AsType[*knownhosts.KeyError](err); ok {
		if len(wrong.Want) == 0 {
			host, port, splitErr := net.SplitHostPort(k.addr)
			if splitErr != nil {
				host, port = k.addr, "22"
			}
			k.failed = ErrUnknownHost.With("host", k.addr).With("type", key.Type()).
				With("fingerprint", ssh.FingerprintSHA256(key)).With("files", k.files).
				With("connect", "sftp -P "+port+" USER@"+host)
		} else {
			k.failed = k.changed(offered, wrong.Want)
		}
	} else if _, ok := errors.AsType[*knownhosts.RevokedError](err); ok {
		k.failed = ErrHostKeyRevoked.With("host", k.addr)
	} else {
		k.failed = ErrKnownHosts.Wrap(err)
	}
	return k.failed
}

func (k *hostKeys) changed(offered string, want []knownhosts.KnownKey) error {
	at := make([]string, len(want))
	for i, w := range want {
		at[i] = fmt.Sprintf("%s:%d (%s %s)", w.Filename, w.Line, w.Key.Type(), ssh.FingerprintSHA256(w.Key))
	}
	return ErrHostKeyChanged.With("host", k.addr).With("offered", offered).
		With("known", strings.Join(at, "\n            ")).
		With("remove", `ssh-keygen -R "`+knownhosts.Normalize(k.addr)+`"`)
}

// otherType explains a server that has no key of any type known for it, or
// returns nil if err is something else.
func (k *hostKeys) otherType(err error) error {
	negotiation, ok := errors.AsType[*ssh.AlgorithmNegotiationError](err)
	if !ok || len(k.known) == 0 || negotiation.What != "host key" {
		return nil
	}
	return k.changed("no key of a known type, only "+strings.Join(negotiation.RequestedAlgorithms, ", "), k.known)
}

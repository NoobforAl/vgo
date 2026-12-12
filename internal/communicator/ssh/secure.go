// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	xssh "golang.org/x/crypto/ssh"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/keys"
)

const (
	privateKeyFile = "private_key"
	newKeyFile     = "private_key.new"
)

// preferredKeyTypes is Vagrant's order for config.ssh.key_type "auto".
var preferredKeyTypes = []struct{ algorithm, name string }{
	{"ssh-ed25519", "ed25519"},
	{"ecdsa-sha2-nistp256", "ecdsa256"},
	{"ecdsa-sha2-nistp521", "ecdsa521"},
	{"ecdsa-sha2-nistp384", "ecdsa384"},
	{"ssh-rsa", "rsa"},
}

// SecureAccess replaces Vagrant's insecure key, as Vagrant does when
// config.ssh.insert_key is on: only when the machine is reached with an insecure
// key (or with a password and no key), it makes a key for this machine, has the
// guest trust it, stores it as private_key in the data directory of the machine
// and then has the guest forget the insecure keys.
//
// The insecure keys are removed only after a login with the new key has worked
// and the provider names the stored key, so vgo always holds a key the machine
// trusts. c must come from Connect.
func SecureAccess(ctx context.Context, m core.MachineContext, c core.Communicator, g core.Guest) error {
	comm, ok := c.(*Communicator)
	if !ok {
		return ErrInsertKey.With("reason", fmt.Sprintf("the communicator %T is not an SSH communicator", c))
	}
	if !comm.cfg.InsertKey.V {
		return nil
	}
	insecure, err := comm.usesInsecureKey(ctx)
	if err != nil || !insecure {
		return err
	}
	if len(comm.cfg.PrivateKeyPath.V) > 0 {
		// vgo goes on using the configured keys, so a new one would never be
		// used, and removing the insecure key could lock vgo out.
		m.UI().Warn("The machine is reached with Vagrant's insecure key, which anyone can use. It is not replaced " +
			"because config.ssh.private_key_path is set: a new key would not be used.")
		return nil
	}
	if g == nil {
		return ErrInsertKey.With("reason", "the guest system is unknown; set config.ssh.insert_key = false")
	}
	return comm.replaceKey(ctx, m, g)
}

// usesInsecureKey reports whether one of the keys tried is one of Vagrant's, or
// the machine is reached with a password alone.
func (c *Communicator) usesInsecureKey(ctx context.Context) (bool, error) {
	info, err := c.sshInfo(ctx)
	if err != nil {
		return false, err
	}
	if info == nil {
		return false, ErrNotReady
	}
	if len(info.PrivateKeyPaths) == 0 {
		return c.cfg.Password.V != "", nil
	}
	for _, path := range info.PrivateKeyPaths {
		signer, err := c.loadKey(path)
		if err != nil {
			return false, err
		}
		insecure, err := keys.IsInsecure(signer.public)
		signer.secret.Destroy()
		if err != nil || insecure {
			return insecure, err
		}
	}
	return false, nil
}

func (c *Communicator) replaceKey(ctx context.Context, m core.MachineContext, g core.Guest) (err error) {
	ui := m.UI()
	ui.Detail("Vagrant insecure key detected. vgo will automatically replace\n" +
		"this with a newly generated keypair for better security.")

	keyType, err := c.chooseKeyType(ctx)
	if err != nil {
		return err
	}
	pair, err := keys.Generate(keyType)
	if err != nil {
		return err
	}
	defer clear(pair.Private)

	// The new key is on disk before the machine learns of it. The empty write
	// first makes the directory, behind vgo's ownership guard.
	if err = m.Data().WriteFile(newKeyFile, nil); err != nil {
		return err
	}
	newPath := filepath.Join(m.Data().Dir(), newKeyFile)
	path := filepath.Join(m.Data().Dir(), privateKeyFile)
	defer func() {
		if removeErr := os.Remove(newPath); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	if err = keys.Write(newPath, pair.Private); err != nil {
		return err
	}

	ui.Detail("Inserting generated public key within guest...")
	if err = g.InsertPublicKey(ctx, c, pair.Public); err != nil {
		return err
	}
	if err = c.verifyKey(ctx, newPath); err != nil {
		return errors.Join(
			ErrInsertKey.With("reason", "the machine does not accept the new key, so the insecure one stays").Wrap(err),
			g.RemovePublicKey(ctx, c, pair.Public))
	}
	if err = keys.Rename(newPath, path); err != nil {
		return errors.Join(err, g.RemovePublicKey(ctx, c, pair.Public))
	}

	// From here on the stored key is the one to use. Remove the insecure keys
	// only if the provider agrees.
	if err = c.Close(); err != nil {
		return err
	}
	info, err := c.sshInfo(ctx)
	if err != nil {
		return err
	}
	if info == nil || !usesOnly(info.PrivateKeyPaths, path) {
		return ErrInsertKey.With("reason", "the provider does not use the new key "+path+", so the insecure one stays")
	}

	ui.Detail("Removing insecure key from the guest if it's present...")
	insecure, err := keys.InsecurePublicKeys()
	if err != nil {
		return err
	}
	for _, line := range insecure {
		if err = g.RemovePublicKey(ctx, c, line); err != nil {
			return err
		}
	}
	ui.Detail("Key inserted! Disconnecting and reconnecting using new SSH key...")
	if err = c.Close(); err != nil {
		return err
	}
	_, err = c.client(ctx)
	return err
}

// usesOnly reports whether paths is the one file want.
func usesOnly(paths []string, want string) bool {
	if len(paths) != 1 {
		return false
	}
	have, errHave := os.Stat(paths[0])
	wanted, errWant := os.Stat(want)
	return errHave == nil && errWant == nil && os.SameFile(have, wanted)
}

// verifyKey logs in with the key at path and nothing else.
func (c *Communicator) verifyKey(ctx context.Context, path string) error {
	info, err := c.sshInfo(ctx)
	if err != nil {
		return err
	}
	if info == nil {
		return ErrNotReady
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	signer, err := c.loadKey(path)
	if err != nil {
		return err
	}
	auth := &authentication{signers: []*fileSigner{signer}}
	defer auth.close()
	conn, err := c.dialLocked(ctx, info, []xssh.AuthMethod{xssh.PublicKeys(signer)})
	if err != nil {
		return err
	}
	conn.close()
	return nil
}

// chooseKeyType applies config.ssh.key_type to what the machine accepts.
func (c *Communicator) chooseKeyType(ctx context.Context) (string, error) {
	wanted := c.cfg.KeyType.V
	var out bytes.Buffer
	status, err := c.Execute(ctx, core.GuestCommand{Line: "sshd -T | grep key", Sudo: true, Stdout: &out})
	if err != nil {
		return "", err
	}
	var accepted []string
	if status == 0 {
		accepted = acceptedAlgorithms(out.String())
	}
	if len(accepted) == 0 {
		// The machine would not say. rsa is what every box accepts, and what
		// Vagrant falls back to.
		if wanted == "auto" || wanted == "" {
			return "rsa", nil
		}
		return wanted, nil
	}
	var available []string
	for _, known := range preferredKeyTypes {
		for _, algorithm := range accepted {
			// An rsa key signs with rsa-sha2 too.
			if algorithm == known.algorithm || known.name == "rsa" && strings.HasPrefix(algorithm, "rsa-sha2-") {
				if wanted == "auto" || wanted == "" || wanted == known.name {
					return known.name, nil
				}
				available = append(available, known.name)
				break
			}
		}
	}
	return "", ErrKeyTypeUnsupportedByServer.With("type", wanted).With("available", strings.Join(available, ", "))
}

// acceptedAlgorithms reads the key algorithms from "sshd -T".
func acceptedAlgorithms(output string) []string {
	options := map[string]string{}
	for line := range strings.Lines(output) {
		if name, value, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			options[name] = value
		}
	}
	for _, name := range []string{"pubkeyacceptedalgorithms", "pubkeyacceptedkeytypes", "hostkeyalgorithms"} {
		if value, ok := options[name]; ok {
			return strings.Split(value, ",")
		}
	}
	return nil
}

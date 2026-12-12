// Package keys holds Vagrant's public insecure keys, makes new SSH keys and
// keeps key files readable by their owner only.
//
// The files in insecure/ are copied from the keys/ directory of HashiCorp
// Vagrant. They are public: anyone can log in to a machine that trusts them.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package keys

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"embed"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/state"
)

// ErrKeyType is returned for a kind of key vgo cannot make.
var ErrKeyType = apperr.New("ssh_key_type_unknown",
	"vgo cannot make a key of type %{type}; accepted: auto, ed25519, ecdsa256, ecdsa384, ecdsa521, rsa")

// comment ends the public key lines of new keys, as in Vagrant.
const comment = "vagrant"

const rsaBits = 2048 // what Vagrant makes

//go:embed insecure
var insecureFS embed.FS

// insecureNames are in the order Vagrant tries the keys.
var insecureNames = []string{"vagrant.key.ed25519", "vagrant.key.rsa"}

// insecureDir is where Vagrant puts them too.
const insecureDir = "insecure_private_keys"

// insecurePublic parses the public halves of the insecure keys once.
var insecurePublic = sync.OnceValues(func() ([]ssh.PublicKey, error) {
	var out []ssh.PublicKey
	for _, name := range insecureNames {
		data, err := insecureFS.ReadFile("insecure/" + name)
		if err != nil {
			return nil, fmt.Errorf("read the built-in key %s: %w", name, err)
		}
		signer, err := ssh.ParsePrivateKey(data)
		if err != nil {
			return nil, fmt.Errorf("parse the built-in key %s: %w", name, err)
		}
		out = append(out, signer.PublicKey())
	}
	return out, nil
})

// Insecure writes Vagrant's PUBLIC insecure private keys under the home,
// readable by the owner only, and returns their paths.
func Insecure(home *state.Home) ([]string, error) {
	dir, err := home.Ensure(insecureDir)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(insecureNames))
	for _, name := range insecureNames {
		data, err := insecureFS.ReadFile("insecure/" + name)
		if err != nil {
			return nil, fmt.Errorf("read the built-in key %s: %w", name, err)
		}
		path := filepath.Join(dir, name)
		// Another machine may be reading the file: leave a good one alone.
		have, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("read %q: %w", path, err)
		}
		if bytes.Equal(have, data) {
			err = Protect(path)
		} else {
			err = Write(path, data)
		}
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// InsecurePublicKeys returns the authorized_keys lines that trust the insecure
// keys, without comments.
func InsecurePublicKeys() ([]string, error) {
	public, err := insecurePublic()
	if err != nil {
		return nil, err
	}
	lines := make([]string, 0, len(public))
	for _, k := range public {
		lines = append(lines, authorizedKey(k))
	}
	return lines, nil
}

// IsInsecure reports whether k is the public half of one of the insecure keys.
func IsInsecure(k ssh.PublicKey) (bool, error) {
	public, err := insecurePublic()
	if err != nil {
		return false, err
	}
	for _, known := range public {
		if bytes.Equal(known.Marshal(), k.Marshal()) {
			return true, nil
		}
	}
	return false, nil
}

func authorizedKey(k ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
}

// Pair is a new key.
type Pair struct {
	// Private is the key in the OpenSSH format, not encrypted. The caller
	// wipes it once it is stored.
	Private []byte
	// Public is the authorized_keys line, without a line ending.
	Public string
}

// Generate makes a key of the type that config.ssh.key_type names. "auto" and ""
// make an ed25519 key.
func Generate(keyType string) (Pair, error) {
	private, err := generate(keyType)
	if err != nil {
		return Pair{}, err
	}
	public, err := ssh.NewPublicKey(private.Public())
	if err != nil {
		return Pair{}, fmt.Errorf("make the public key: %w", err)
	}
	block, err := ssh.MarshalPrivateKey(private, comment)
	if err != nil {
		return Pair{}, fmt.Errorf("encode the private key: %w", err)
	}
	pair := Pair{Private: pem.EncodeToMemory(block), Public: authorizedKey(public) + " " + comment}
	clear(block.Bytes)
	// The other kinds of key hold numbers that cannot be wiped.
	if k, ok := private.(ed25519.PrivateKey); ok {
		clear(k)
	}
	return pair, nil
}

// privateKey is what every private key of the standard library offers.
type privateKey interface {
	Public() crypto.PublicKey
}

func generate(keyType string) (privateKey, error) {
	var (
		key privateKey
		err error
	)
	switch keyType {
	case "auto", "", "ed25519":
		_, k, failed := ed25519.GenerateKey(rand.Reader)
		if failed != nil {
			return nil, fmt.Errorf("generate an ed25519 key: %w", failed)
		}
		key = k
	case "ecdsa256":
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "ecdsa384":
		key, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	case "ecdsa521":
		key, err = ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	case "rsa":
		key, err = rsa.GenerateKey(rand.Reader, rsaBits)
	default:
		return nil, ErrKeyType.With("type", keyType)
	}
	if err != nil {
		return nil, fmt.Errorf("generate a %s key: %w", keyType, err)
	}
	return key, nil
}

// Write replaces the file at path with data that only the owner can read. The
// directory must exist. The permissions are set before the data is written, and
// readers see the old content or the new, never a part.
func Write(path string, data []byte) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("write %q: %w", path, err)
	}
	closed := false
	defer func() {
		if err == nil {
			return
		}
		if !closed {
			err = errors.Join(err, tmp.Close())
		}
		if removeErr := os.Remove(tmp.Name()); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	if err := Protect(tmp.Name()); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("write %q: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("write %q: %w", path, err)
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %q: %w", path, err)
	}
	return Rename(tmp.Name(), path)
}

// Rename is os.Rename, retried for a moment: on Windows a virus scanner or a
// reader of the target makes it fail briefly.
func Rename(from, to string) error {
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := os.Rename(from, to)
		if err == nil {
			return nil
		}
		if !errors.Is(err, fs.ErrPermission) || time.Now().After(deadline) {
			return fmt.Errorf("replace %q: %w", to, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

package keys

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/state"
)

func testHome(t *testing.T) *state.Home {
	t.Helper()
	dir := filepath.Join(keyDir(t), "home")
	p := platform.Host()
	p.LookupEnv = func(key string) (string, bool) {
		if key == "VGO_HOME" {
			return dir, true
		}
		return "", false
	}
	home, err := state.NewHome(p)
	if err != nil {
		t.Fatal(err)
	}
	return home
}

func readSigner(t *testing.T, path string) ssh.Signer {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return signer
}

func TestInsecure(t *testing.T) {
	home := testHome(t)
	paths, err := Insecure(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 {
		t.Fatalf("got %d paths", len(paths))
	}
	lines, err := InsecurePublicKeys()
	if err != nil {
		t.Fatal(err)
	}
	// What vagrant.pub, the file box makers install, holds.
	want := []string{
		"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIN1YdxBpNlzxDqfJyw/QKow1F+wvG9hXGoqiysfJOn5Y",
		"ssh-rsa AAAAB3NzaC1yc2EAAAABIwAAAQEA6NF8iallvQVp22WDkTkyrtvp9eWW6A8YVr+kz4TjGYe7gHzIw+niNltGEFHzD8+v1I2YJ6oXevct1YeS0o9HZyN1Q9qgCgzUFtdOKLv6IedplqoPkcmF0aYet2PkEDo3MlTBckFXPITAMzF8dJSIFo9D8HfdOV0IAdx4O7PtixWKn5y2hMNG0zQPyUecp4pzC6kivAIhyfHilFR61RGL+GPXQ2MWZWFYbAGjyiYJnAmCP3NOTd0jMZEnDkbUvxhMmBYSdETk1rRgm+R4LOzFUGaHqHDLKLX+FIPKcF96hrucXzcWyLbIbEgE98OHlnVYCzRdK8jlqm8tehUc9c9WhQ==",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("public keys:\n%s", strings.Join(lines, "\n"))
	}
	for i, path := range paths {
		signer := readSigner(t, path)
		if got := authorizedKey(signer.PublicKey()); got != lines[i] {
			t.Errorf("%s holds %s", path, got)
		}
		insecure, err := IsInsecure(signer.PublicKey())
		if err != nil || !insecure {
			t.Errorf("IsInsecure(%s) = %v, %v", path, insecure, err)
		}
		if !strings.HasPrefix(path, home.Dir()) {
			t.Errorf("%s is outside the home", path)
		}
		assertProtected(t, path)
	}

	// A damaged file is restored.
	if err := os.WriteFile(paths[0], []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := Insecure(home)
	if err != nil {
		t.Fatal(err)
	}
	readSigner(t, again[0])
	assertProtected(t, again[0])
}

func TestInsecureRefusesForeignHome(t *testing.T) {
	home := testHome(t)
	if err := os.MkdirAll(home.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home.Dir(), "setup_version"), []byte("1.5"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Insecure(home); apperr.ExitCode(err) == 0 {
		t.Fatal("wrote into a Vagrant home")
	}
}

func TestGenerate(t *testing.T) {
	types := map[string]string{
		"auto":     ssh.KeyAlgoED25519,
		"ed25519":  ssh.KeyAlgoED25519,
		"ecdsa256": ssh.KeyAlgoECDSA256,
		"ecdsa384": ssh.KeyAlgoECDSA384,
		"ecdsa521": ssh.KeyAlgoECDSA521,
		"rsa":      ssh.KeyAlgoRSA,
	}
	for keyType, algorithm := range types {
		t.Run(keyType, func(t *testing.T) {
			pair, err := Generate(keyType)
			if err != nil {
				t.Fatal(err)
			}
			signer, err := ssh.ParsePrivateKey(pair.Private)
			if err != nil {
				t.Fatal(err)
			}
			public, comment, _, rest, err := ssh.ParseAuthorizedKey([]byte(pair.Public))
			if err != nil {
				t.Fatal(err)
			}
			if public.Type() != algorithm || comment != "vagrant" || len(rest) != 0 || strings.Contains(pair.Public, "\n") {
				t.Errorf("public line %q", pair.Public)
			}
			if !bytes.Equal(public.Marshal(), signer.PublicKey().Marshal()) {
				t.Error("the two halves do not belong together")
			}
			insecure, err := IsInsecure(public)
			if err != nil || insecure {
				t.Errorf("IsInsecure = %v, %v", insecure, err)
			}
			if _, err := base64.StdEncoding.DecodeString(strings.Fields(pair.Public)[1]); err != nil {
				t.Error(err)
			}
		})
	}
	a, errA := Generate("ed25519")
	b, errB := Generate("ed25519")
	if errA != nil || errB != nil || a.Public == b.Public {
		t.Errorf("two keys are the same, or failed: %v %v", errA, errB)
	}
	if _, err := Generate("dsa"); apperr.Class(err) != apperr.Class(ErrKeyType) {
		t.Errorf("Generate(dsa): %v", err)
	}
}

func TestWrite(t *testing.T) {
	dir := keyDir(t)
	path := filepath.Join(dir, "private_key")
	for _, content := range []string{"first", "second"} {
		if err := Write(path, []byte(content)); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != content {
			t.Fatalf("read %q, %v", got, err)
		}
		assertProtected(t, path)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Errorf("temporary files are left: %v %v", entries, err)
	}
	if err := Write(filepath.Join(dir, "missing", "key"), nil); err == nil {
		t.Error("wrote into a directory that does not exist")
	}
}

func TestProtectDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Protect(dir); err != nil {
		t.Fatal(err)
	}
	// The owner can still use it.
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("mode %v, %v", info.Mode(), err)
		}
	}
	if err := Protect(filepath.Join(dir, "none")); err == nil {
		t.Error("protected a file that does not exist")
	}
}

// keyDir is t.TempDir for key files: on Windows a virus scanner may hold a new
// file for a moment, and t.TempDir does not wait for it when removing.
func keyDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "vgo-keys")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(10 * time.Second)
		for err := os.RemoveAll(dir); err != nil; err = os.RemoveAll(dir) {
			if time.Now().After(deadline) {
				t.Error(err)
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	return dir
}

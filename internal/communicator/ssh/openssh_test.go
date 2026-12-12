package ssh

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/keys"
)

// openSSH finds the client "vgo ssh" would start: on Windows the one of the
// system, which checks who may read a key file.
func openSSH(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		path := filepath.Join(os.Getenv("SystemRoot"), "System32", "OpenSSH", "ssh.exe")
		if _, err := os.Stat(path); err == nil {
			return path
		}
	} else if path, err := exec.LookPath("ssh"); err == nil {
		return path
	}
	t.Skip("no OpenSSH client")
	return ""
}

func TestOpenSSHUsesTheKeyFiles(t *testing.T) {
	client := openSSH(t)
	s := newServer(t)
	paths, public := InsecureFiles(t)
	for _, keyType := range []string{"ed25519", "ecdsa521", "rsa"} {
		pair, err := keys.Generate(keyType)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(keyDir(t), "private_key")
		if err := keys.Write(path, pair.Private); err != nil {
			t.Fatal(err)
		}
		paths, public = append(paths, path), append(public, pair.Public)
	}
	s.authorize(public...)

	for i, path := range paths {
		out, err := exec.CommandContext(limited(t), client, "-F", "none", "-n",
			"-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none",
			"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile="+os.DevNull, "-o", "LogLevel=ERROR",
			// The insecure RSA key is old: allow its signature as Vagrant does.
			"-o", "PubkeyAcceptedKeyTypes=+ssh-rsa",
			"-i", path, "-p", strconv.Itoa(s.port()), "vagrant@127.0.0.1", "echo in").CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "in" {
			t.Errorf("key %d (%s): %v: %s", i, path, err, out)
		}
	}
	if got := len(s.seen(&s.methods)); got != len(paths) {
		t.Errorf("%d logins for %d keys", got, len(paths))
	}
}

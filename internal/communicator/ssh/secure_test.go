package ssh_test

// SecureAccess with the real guests against the test server: what happens to
// authorized_keys is what a machine would see.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/communicator/ssh"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/guest"
)

type secureCase struct {
	server *ssh.TestServer
	m      *ssh.TestMachine
	c      core.Communicator
	g      core.Guest

	insecure   []string // the key files of the box
	privateKey string   // where the new key goes
	public     []string // the public insecure keys
}

// freshBox is a machine that trusts Vagrant's insecure keys, and another key of
// its maker.
func freshBox(t *testing.T, keyType string, change func(*config.SSH)) *secureCase {
	t.Helper()
	s := &secureCase{server: ssh.NewTestServer(t)}
	s.insecure, s.public = ssh.InsecureFiles(t)
	s.server.Authorize(s.public[0]+" vagrant insecure public key",
		s.public[1]+" vagrant insecure public key",
		"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIKGkkvz8VeLDZbTaHtAvHTnzlVnQYVQkKAB4CObR/b8d maker")
	s.m = ssh.NewTestMachine(t, func(cfg *config.SSH) {
		cfg.KeyType.V = keyType
		if change != nil {
			change(cfg)
		}
	})
	s.privateKey = filepath.Join(s.m.Data().Dir(), "private_key")
	// As the provider does: the machine's own key once there is one.
	s.c = ssh.NewTestCommunicator(t, s.m, func(context.Context) (*core.SSHInfo, error) {
		paths := s.insecure
		if configured := s.m.Config().SSH.PrivateKeyPath.V; len(configured) > 0 {
			paths = configured
		} else if _, err := os.Stat(s.privateKey); err == nil {
			paths = []string{s.privateKey}
		}
		return &core.SSHInfo{Host: "127.0.0.1", Port: s.server.Port(), Username: "vagrant", PrivateKeyPaths: paths}, nil
	})
	var err error
	if s.g, err = guest.Detect(t.Context(), nil, "linux"); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *secureCase) untouched(t *testing.T) {
	t.Helper()
	got := s.server.AuthorizedKeys()
	for _, key := range s.public {
		if !strings.Contains(got, key) {
			t.Errorf("an insecure key is gone:\n%s", got)
		}
	}
	for _, name := range []string{"private_key", "private_key.new"} {
		if _, err := os.Stat(filepath.Join(s.m.Data().Dir(), name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s exists: %v", name, err)
		}
	}
}

func TestSecureAccess(t *testing.T) {
	for keyType, accepted := range map[string]struct{ sshd, algorithm string }{
		"auto":     {"pubkeyacceptedalgorithms rsa-sha2-512,ssh-ed25519\n", "ssh-ed25519"},
		"ecdsa384": {"pubkeyacceptedalgorithms ecdsa-sha2-nistp384\n", "ecdsa-sha2-nistp384"},
		"rsa":      {"pubkeyacceptedkeytypes rsa-sha2-256\n", "ssh-rsa"},
	} {
		t.Run(keyType, func(t *testing.T) {
			s := freshBox(t, keyType, nil)
			s.server.SetSSHD(accepted.sshd)
			if err := ssh.SecureAccess(t.Context(), s.m, s.c, s.g); err != nil {
				t.Fatalf("%v\n%s", err, s.m.Messages())
			}
			public := ssh.PublicOf(t, s.privateKey)
			if !strings.HasPrefix(public, accepted.algorithm+" ") {
				t.Errorf("the new key is %s", public)
			}
			want := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIKGkkvz8VeLDZbTaHtAvHTnzlVnQYVQkKAB4CObR/b8d maker\n" +
				public + " vagrant\n"
			if got := s.server.AuthorizedKeys(); got != want {
				t.Errorf("authorized_keys:\n%q\nwant:\n%q", got, want)
			}
			if _, err := os.Stat(s.privateKey + ".new"); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("private_key.new: %v", err)
			}
			// The next command logs in with the new key.
			if status, err := s.c.Execute(t.Context(), core.GuestCommand{Line: "true"}); err != nil || status != 0 {
				t.Errorf("%d %v", status, err)
			}
			if last := s.server.LastLogin(); last != "publickey "+public {
				t.Errorf("logged in with %s", last)
			}
			// Running it again changes nothing.
			if err := ssh.SecureAccess(t.Context(), s.m, s.c, s.g); err != nil {
				t.Fatal(err)
			}
			if got := s.server.AuthorizedKeys(); got != want {
				t.Errorf("after a second run:\n%q", got)
			}
			for _, message := range []string{"insecure key detected", "Inserting generated public key", "Removing insecure key", "Key inserted!"} {
				if !strings.Contains(s.m.Messages(), message) {
					t.Errorf("no %q in %s", message, s.m.Messages())
				}
			}
		})
	}
}

// What must never happen: an insecure key removed before vgo holds another key
// the machine accepts.
func TestSecureAccessKeepsAWayIn(t *testing.T) {
	t.Run("the new key is not accepted", func(t *testing.T) {
		s := freshBox(t, "auto", nil)
		// sshd reads another file than the one the guest writes.
		s.server.IgnoreNewKeys()
		err := ssh.SecureAccess(t.Context(), s.m, s.c, s.g)
		if !errors.Is(err, ssh.ErrInsertKey) || !errors.Is(err, ssh.ErrAuthentication) {
			t.Fatalf("%v", err)
		}
		s.untouched(t)
		if strings.Count(s.server.AuthorizedKeys(), "\n") != 3 {
			t.Errorf("the key that was tried stays:\n%s", s.server.AuthorizedKeys())
		}
	})
	t.Run("the insert fails", func(t *testing.T) {
		s := freshBox(t, "auto", nil)
		want := errors.New("disk full")
		err := ssh.SecureAccess(t.Context(), s.m, s.c, failingGuest{s.g, want, nil})
		if !errors.Is(err, want) {
			t.Fatalf("%v", err)
		}
		s.untouched(t)
	})
	t.Run("the removal fails", func(t *testing.T) {
		s := freshBox(t, "auto", nil)
		want := errors.New("read only")
		err := ssh.SecureAccess(t.Context(), s.m, s.c, failingGuest{s.g, nil, want})
		if !errors.Is(err, want) {
			t.Fatalf("%v", err)
		}
		// vgo holds the new key and the machine accepts it.
		if !strings.Contains(s.server.AuthorizedKeys(), ssh.PublicOf(t, s.privateKey)) {
			t.Error("the new key is not trusted")
		}
	})
	t.Run("the provider does not use the new key", func(t *testing.T) {
		s := freshBox(t, "auto", nil)
		c := ssh.NewTestCommunicator(t, s.m, func(context.Context) (*core.SSHInfo, error) {
			return &core.SSHInfo{Host: "127.0.0.1", Port: s.server.Port(), PrivateKeyPaths: s.insecure}, nil
		})
		if err := ssh.SecureAccess(t.Context(), s.m, c, s.g); !errors.Is(err, ssh.ErrInsertKey) {
			t.Fatalf("%v", err)
		}
		for _, key := range s.public {
			if !strings.Contains(s.server.AuthorizedKeys(), key) {
				t.Errorf("an insecure key is gone:\n%s", s.server.AuthorizedKeys())
			}
		}
	})
	t.Run("the type is not accepted", func(t *testing.T) {
		s := freshBox(t, "ed25519", nil)
		s.server.SetSSHD("pubkeyacceptedalgorithms rsa-sha2-512,ecdsa-sha2-nistp256\n")
		err := ssh.SecureAccess(t.Context(), s.m, s.c, s.g)
		if !errors.Is(err, ssh.ErrKeyTypeUnsupportedByServer) || !strings.Contains(err.Error(), "ecdsa256, rsa") {
			t.Fatalf("%v", err)
		}
		s.untouched(t)
	})
	t.Run("no guest", func(t *testing.T) {
		s := freshBox(t, "auto", nil)
		if err := ssh.SecureAccess(t.Context(), s.m, s.c, nil); !errors.Is(err, ssh.ErrInsertKey) {
			t.Fatalf("%v", err)
		}
		s.untouched(t)
	})
}

type failingGuest struct {
	core.Guest

	insert, remove error
}

func (g failingGuest) InsertPublicKey(ctx context.Context, c core.Communicator, key string) error {
	if g.insert != nil {
		return g.insert
	}
	return g.Guest.InsertPublicKey(ctx, c, key)
}

func (g failingGuest) RemovePublicKey(ctx context.Context, c core.Communicator, key string) error {
	if g.remove != nil {
		return g.remove
	}
	return g.Guest.RemovePublicKey(ctx, c, key)
}

func TestSecureAccessLeavesAlone(t *testing.T) {
	t.Run("insert_key off", func(t *testing.T) {
		s := freshBox(t, "auto", func(cfg *config.SSH) { cfg.InsertKey.V = false })
		if err := ssh.SecureAccess(t.Context(), s.m, s.c, s.g); err != nil {
			t.Fatal(err)
		}
		s.untouched(t)
	})
	t.Run("a configured key path", func(t *testing.T) {
		s := freshBox(t, "auto", nil)
		s.m.Config().SSH.PrivateKeyPath.V = s.insecure
		if err := ssh.SecureAccess(t.Context(), s.m, s.c, s.g); err != nil {
			t.Fatal(err)
		}
		s.untouched(t)
		if !strings.Contains(s.m.Messages(), "private_key_path") {
			t.Errorf("messages %s", s.m.Messages())
		}
	})
	t.Run("a key of the box maker", func(t *testing.T) {
		own, public := ssh.KeyFile(t)
		s := freshBox(t, "auto", nil)
		s.server.Authorize(public)
		s.insecure = []string{own}
		if err := ssh.SecureAccess(t.Context(), s.m, s.c, s.g); err != nil {
			t.Fatal(err)
		}
		if got := s.server.AuthorizedKeys(); got != public+"\n" {
			t.Errorf("authorized_keys %q", got)
		}
		if s.m.Messages() != "" {
			t.Errorf("messages %s", s.m.Messages())
		}
	})
}

func TestGuestKeysAndHalt(t *testing.T) {
	s := freshBox(t, "auto", nil)
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMs4sEc7K9wVAMGgPJXEXI5vGHc2F4CXgzmCqPM4cLLv it's a \"key\" $(x)"
	// A last line without an ending must not swallow the new one.
	s.server.WriteAuthorizedKeys("ssh-rsa AAAAB3NzaC1yc2E= first\n" + s.public[0])
	for range 2 {
		if err := s.g.InsertPublicKey(t.Context(), s.c, key+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	want := "ssh-rsa AAAAB3NzaC1yc2E= first\n" + s.public[0] + "\n" + key + "\n"
	if got := s.server.AuthorizedKeys(); got != want {
		t.Errorf("after inserting twice: %q", got)
	}
	for range 2 {
		// With another comment than the one in the file.
		if err := s.g.RemovePublicKey(t.Context(), s.c, strings.Join(strings.Fields(key)[:2], " ")+" other"); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.server.AuthorizedKeys(); got != "ssh-rsa AAAAB3NzaC1yc2E= first\n"+s.public[0]+"\n" {
		t.Errorf("after removing: %q", got)
	}

	for name, command := range map[string]string{"alpine": "poweroff sudo=1", "linux": ""} {
		g, err := guest.Detect(t.Context(), s.c, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := g.Halt(t.Context(), s.c); err != nil {
			t.Fatal(err)
		}
		got := strings.TrimSpace(s.server.Halted())
		// What the linux guest runs depends on the init system of the test host.
		if command == "" && !slices.Contains([]string{"systemctl poweroff sudo=1", "shutdown -h now sudo=1"}, got) ||
			command != "" && got != command {
			t.Errorf("%s halted with %q", name, got)
		}
	}

	// Detection asks the machine.
	g, err := guest.Detect(t.Context(), s.c, "")
	_, alpine := os.Stat("/etc/alpine-release")
	switch {
	case alpine == nil:
		if err != nil || g.Name() != "alpine" {
			t.Errorf("on Alpine: %v %v", g, err)
		}
	case runtime.GOOS == "linux":
		// Which one depends on the test host.
		if err != nil || g.Name() == "alpine" {
			t.Errorf("on Linux: %v %v", g, err)
		}
	case runtime.GOOS == "darwin":
		if err != nil || g.Name() != guest.Darwin {
			t.Errorf("on macOS: %v %v", g, err)
		}
	case !errors.Is(err, guest.ErrNotDetected):
		t.Errorf("Detect: %v %v", g, err)
	}
}

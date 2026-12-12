package sshconfig

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

func running(t *testing.T, vagrantfile string) *harness.Harness {
	t.Helper()
	h := harness.New(t, vagrantfile)
	h.OK(up.Command(h.Registry))
	return h
}

func TestOutput(t *testing.T) {
	h := running(t, harness.Single)
	h.World.SetSSHInfo(&core.SSHInfo{
		Host: "127.0.0.1", Port: 2222, Username: "vagrant",
		PrivateKeyPaths: []string{"keys/one", "with space/100%"},
	})
	h.OK(Command(h.Registry))
	slash := func(rel string) string { return filepath.Join(h.Root, rel) }
	quoted := func(path string) string {
		if strings.Contains(path, " ") {
			return `"` + path + `"`
		}
		return path
	}
	want := `Host default
  HostName 127.0.0.1
  User vagrant
  Port 2222
  UserKnownHostsFile /dev/null
  StrictHostKeyChecking no
  PasswordAuthentication no
  IdentityFile ` + quoted(slash("keys/one")) + `
  IdentityFile ` + quoted(slash("with space/100%%")) + `
  IdentitiesOnly yes
  LogLevel FATAL
  PubkeyAcceptedKeyTypes +ssh-rsa
  HostKeyAlgorithms +ssh-rsa

`
	if got := h.Stdout.String(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := h.UI.Text("machine"); !strings.Contains(got, "ssh-config,Host default\n") {
		t.Errorf("no record: %s", got)
	}
}

func TestSettingsAndHost(t *testing.T) {
	h := running(t, `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.ssh.username = "admin"
  c.ssh.port = 2200
  c.ssh.forward_agent = true
  c.ssh.verify_host_key = :accept_new
  c.ssh.keys_only = false
  c.ssh.proxy_command = "nc %h %p"
  c.ssh.disable_deprecated_algorithms = true
end
`)
	h.OK(Command(h.Registry), "--host", "box")
	want := `Host box
  HostName 127.0.0.1
  User admin
  Port 2200
  PasswordAuthentication no
  LogLevel FATAL
  ForwardAgent yes
  ProxyCommand nc %h %p

`
	if got := h.Stdout.String(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestWindowsPathsUseSlashes(t *testing.T) {
	h := running(t, harness.Single)
	h.OS = "windows"
	h.World.SetSSHInfo(&core.SSHInfo{
		Host: "127.0.0.1", Port: 1, Username: "u", PrivateKeyPaths: []string{`k\ey`},
	})
	h.OK(Command(h.Registry))
	line := "IdentityFile " + strings.ReplaceAll(filepath.Join(h.Root, `k\ey`), `\`, "/")
	if got := strings.ReplaceAll(h.Stdout.String(), `"`, ""); !strings.Contains(got, line) {
		t.Errorf("no %q in:\n%s", line, got)
	}
}

func TestNotReady(t *testing.T) {
	h := harness.New(t, harness.Single)
	if _, err := h.Run(Command(h.Registry)); !errors.Is(err, project.ErrSSHNotReady) {
		t.Errorf("got %v", err)
	}
	if h.Stdout.Len() != 0 {
		t.Errorf("wrote %q", h.Stdout)
	}
}

func TestNoLineCanBeAdded(t *testing.T) {
	h := running(t, harness.Single)
	if _, err := h.Run(Command(h.Registry), "--host", "a\n  ProxyCommand evil"); !errors.Is(err, errControlCharacter) {
		t.Errorf("got %v", err)
	}
	if h.Stdout.Len() != 0 {
		t.Errorf("wrote %q", h.Stdout)
	}
}

func TestOtherCommunicator(t *testing.T) {
	h := running(t, `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.communicator = "winrm"
end
`)
	if _, err := h.Run(Command(h.Registry)); !errors.Is(err, project.ErrCommunicatorUnsupported) {
		t.Errorf("got %v", err)
	}
}

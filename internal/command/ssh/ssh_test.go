package sshcmd

import (
	"context"
	"encoding/base64"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/halt"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

// client stands in for the ssh program.
type client struct {
	missing bool
	banner  string // what "ssh" says without arguments
	status  int
	calls   []process.Command
	// cancellable says of each call whether its context can end.
	cancellable []bool
}

func (c *client) LookPath(string) (string, error) {
	if c.missing {
		return "", exec.ErrNotFound
	}
	return "/bin/ssh", nil
}

func (c *client) Run(ctx context.Context, cmd process.Command) (process.Result, error) {
	if len(cmd.Args) == 0 {
		return process.Result{Stdout: []byte(c.banner)}, nil
	}
	c.calls = append(c.calls, cmd)
	c.cancellable = append(c.cancellable, ctx.Done() != nil)
	return process.Result{ExitCode: c.status}, nil
}

func running(t *testing.T, vagrantfile string) (*harness.Harness, *client) {
	t.Helper()
	h := harness.New(t, vagrantfile)
	h.OK(up.Command(h.Registry))
	c := &client{}
	h.Runner = c
	h.World.SetSSHInfo(&core.SSHInfo{
		Host: "127.0.0.1", Port: 2222, Username: "vagrant", PrivateKeyPaths: []string{"key"},
	})
	return h, c
}

var common = []string{
	"-p", "2222", "-o", "LogLevel=FATAL", "-o", "Compression=yes", "-o", "DSAAuthentication=yes",
}

var hostKeys = []string{
	"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null",
	"-o", "PubkeyAcceptedKeyTypes=+ssh-rsa", "-o", "HostKeyAlgorithms=+ssh-rsa",
}

func key(h *harness.Harness) []string {
	return []string{"-i", filepath.Join(h.Root, "key")}
}

// check compares the arguments of ssh with the expected parts.
func check(t *testing.T, got []string, want ...[]string) {
	t.Helper()
	all := slices.Concat(want...)
	if !slices.Equal(got, all) {
		t.Errorf("ssh was given\n%q\nwant\n%q", got, all)
	}
}

func TestInteractive(t *testing.T) {
	h, c := running(t, harness.Single)
	c.status = 42
	code, err := h.Run(Command(h.Registry))
	if err != nil || code != 42 || len(c.calls) != 1 {
		t.Fatalf("exit %d, %v, %d calls", code, err, len(c.calls))
	}
	check(t, c.calls[0].Args, []string{"vagrant@127.0.0.1"}, common,
		[]string{"-o", "IdentitiesOnly=yes"}, hostKeys, key(h))
	if c.calls[0].Path != "/bin/ssh" || c.calls[0].Stdin == nil || c.calls[0].Stdout == nil {
		t.Errorf("ssh needs the terminal: %+v", c.calls[0])
	}
	if c.cancellable[0] {
		t.Error("an interactive session must not be killed by cancelling")
	}
}

func TestCommand(t *testing.T) {
	h, c := running(t, harness.Single)
	h.OK(Command(h.Registry), "-c", "echo 'hi' there", "--", "-v")
	args := c.calls[0].Args
	want := []string{"-v", "-t", `bash -l -c 'echo '\''hi'\'' there'`}
	if got := args[len(args)-3:]; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	for _, extra := range [][]string{{"--tty=false"}, {"-t=false"}} {
		h.OK(Command(h.Registry), append(extra, "--command", "id")...)
		if args := c.calls[len(c.calls)-1].Args; slices.Contains(args, "-t") {
			t.Errorf("%v: got %q", extra, args)
		}
	}
	// An empty command is still a command, and a "-T" of the user wins.
	h.OK(Command(h.Registry), "-c", "", "--", "-T")
	if args := c.calls[len(c.calls)-1].Args; slices.Contains(args, "-t") || args[len(args)-1] != "bash -l -c ''" {
		t.Errorf("got %q", args)
	}
}

func TestPlain(t *testing.T) {
	h, c := running(t, harness.Single)
	h.OK(Command(h.Registry), "--plain")
	check(t, c.calls[0].Args, []string{"127.0.0.1"}, common, hostKeys)
}

func TestSettings(t *testing.T) {
	h, c := running(t, `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.ssh.forward_agent = true
  c.ssh.forward_x11 = true
  c.ssh.forward_env = ["LANG", "TZ"]
  c.ssh.proxy_command = "nc %h %p"
  c.ssh.extra_args = ["-v"]
  c.ssh.ssh_command = "/opt/ssh"
  c.ssh.compression = false
  c.ssh.dsa_authentication = false
  c.ssh.verify_host_key = :always
  c.ssh.disable_deprecated_algorithms = true
  c.ssh.shell = "sh"
end
`)
	h.OK(Command(h.Registry), "-c", "id", "--tty=false")
	check(t, c.calls[0].Args,
		[]string{"vagrant@127.0.0.1", "-p", "2222", "-o", "LogLevel=FATAL", "-o", "IdentitiesOnly=yes"}, key(h),
		[]string{
			"-o", "ForwardX11=yes", "-o", "ForwardX11Trusted=yes", "-o", "ProxyCommand=nc %h %p",
			"-o", "SendEnv=LANG TZ", "-o", "ForwardAgent=yes", "-v", "sh -c 'id'",
		})
	if c.calls[0].Path != "/opt/ssh" {
		t.Errorf("ran %q", c.calls[0].Path)
	}
}

func TestPowershell(t *testing.T) {
	got, ok := strings.CutPrefix(remoteCommand("powershell", "a"), "powershell -encodedCommand ")
	raw, err := base64.StdEncoding.DecodeString(got)
	if !ok || err != nil {
		t.Fatal(got, err)
	}
	if text := strings.ReplaceAll(string(raw), "\x00", ""); text != `$ProgressPreference = "SilentlyContinue"; a` {
		t.Errorf("got %q", text)
	}
	if got := remoteCommand("cmd", "dir"); got != "cmd /C dir" {
		t.Errorf("got %q", got)
	}
}

func TestStates(t *testing.T) {
	h := harness.New(t, harness.Single)
	c := &client{}
	h.Runner = c
	if _, err := h.Run(Command(h.Registry)); !errors.Is(err, errNotCreated) {
		t.Errorf("not created: %v", err)
	}
	h.OK(up.Command(h.Registry))
	h.OK(halt.Command(h.Registry))
	if _, err := h.Run(Command(h.Registry)); !errors.Is(err, errNotRunning) {
		t.Errorf("halted: %v", err)
	}
	if len(c.calls) != 0 {
		t.Errorf("ran %v", c.calls)
	}
}

func TestOneMachineIsNeeded(t *testing.T) {
	h, c := running(t, harness.Multi)
	h.OK(Command(h.Registry))
	if len(c.calls) != 1 {
		t.Fatal("the primary machine was not used")
	}
	h = harness.New(t, `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.define "a"
  c.vm.define "b"
end
`)
	if _, err := h.Run(Command(h.Registry)); !errors.Is(err, core.ErrMultiVMTargetRequired) {
		t.Errorf("got %v", err)
	}
}

func TestMissingAndForeignClient(t *testing.T) {
	h, c := running(t, harness.Single)
	c.missing = true
	if _, err := h.Run(Command(h.Registry)); !errors.Is(err, errUnavailable) {
		t.Errorf("got %v", err)
	}
	h.OS = "windows"
	if _, err := h.Run(Command(h.Registry)); err == nil || !strings.Contains(err.Error(), "Port: 2222") {
		t.Errorf("on Windows the connection is shown: %v", err)
	}
	c.missing, c.banner = false, "PuTTY Link: command-line connection utility"
	if _, err := h.Run(Command(h.Registry)); !errors.Is(err, errPutty) {
		t.Errorf("got %v", err)
	}
}

func TestKeysRequiredForCommand(t *testing.T) {
	h, c := running(t, `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.ssh.password = "secret"
end
`)
	h.World.SetSSHInfo(&core.SSHInfo{Host: "127.0.0.1", Port: 22, Username: "vagrant"})
	if _, err := h.Run(Command(h.Registry), "-c", "id"); !errors.Is(err, errRequiresKeys) {
		t.Errorf("got %v", err)
	}
	h.OK(Command(h.Registry))
	h.Expect("password of config.ssh is not given to ssh")
	if strings.Contains(strings.Join(c.calls[0].Args, " "), "secret") {
		t.Error("the password is on the command line")
	}
}

package winrmcmd

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/communicator/winrm"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/winrmfake"
)

// windows returns a running Windows machine behind a fake endpoint that says
// what it was asked, and fails a command that holds "fail".
func windows(t *testing.T, password, lines string) (*harness.Harness, *winrmfake.Server) {
	t.Helper()
	server := winrmfake.Start(t, winrmfake.Options{
		User: "vagrant", Password: password,
		Handler: func(_ context.Context, c winrmfake.Command) winrmfake.Result {
			if strings.Contains(c.Text(), "fail") {
				return winrmfake.Result{Stderr: "it failed\n", Exit: 9}
			}
			return winrmfake.Result{Stdout: "ran\n"}
		},
	})
	h := harness.New(t, winrmfake.Vagrantfile(lines))
	h.World.SetPorts(core.ForwardedPort{Guest: 5985, Host: server.Port}, core.ForwardedPort{Guest: 3389, Host: 33389})
	h.OK(up.Command(h.Registry))
	return h, server
}

func TestCommand(t *testing.T) {
	h, server := windows(t, "vagrant", "")
	h.OK(Command(h.Registry), "-c", "Get-Date", "--command", "Get-Item a,b")
	if got := h.Stdout.String(); got != "ran\nran\n" {
		t.Errorf("stdout = %q", got)
	}
	commands := server.Commands()
	if len(commands) != 2 || !strings.Contains(commands[0].Script(), "Get-Date") ||
		!strings.Contains(commands[1].Script(), "Get-Item a,b") {
		t.Errorf("ran %+v", commands)
	}

	// The first command that fails ends the run.
	code, err := h.Run(Command(h.Registry), "-c", "fail", "-c", "never")
	if code != 1 || err != nil || len(server.Commands()) != 3 {
		t.Errorf("exit %d, %v, %d commands", code, err, len(server.Commands()))
	}

	h.OK(Command(h.Registry), "-s", "cmd", "-c", "ver")
	if last := server.Commands()[3]; last.Line != "ver" {
		t.Errorf("cmd ran %q", last.Line)
	}
	h.OK(Command(h.Registry), "-e", "-c", "whoami")
	if last := server.Commands()[4]; last.Secret() != "vagrant" ||
		!strings.Contains(last.Script(), "Schedule.Service") {
		t.Errorf("not elevated: %q", last.Text())
	}
}

func TestCommandRefusals(t *testing.T) {
	h, server := windows(t, "vagrant", "")
	for _, args := range [][]string{
		{"-s", "bash", "-c", "x"}, {"-s", "cmd", "-e", "-c", "x"},
	} {
		if _, err := h.Run(Command(h.Registry), args...); !errors.Is(err, errUsage) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if len(server.Commands()) != 0 {
		t.Errorf("ran %+v", server.Commands())
	}

	linux := harness.New(t, harness.Single)
	linux.OK(up.Command(linux.Registry))
	for _, cmd := range []struct{ name string }{{"winrm"}, {"winrm-config"}} {
		command := Command(linux.Registry)
		if cmd.name == "winrm-config" {
			command = ConfigCommand(linux.Registry)
		}
		if _, err := linux.Run(command); !errors.Is(err, winrm.ErrInvalidCommunicator) {
			t.Errorf("%s of a Linux machine: %v", cmd.name, err)
		}
	}

	down := harness.New(t, winrmfake.Vagrantfile(""))
	if _, err := down.Run(Command(down.Registry), "-c", "x"); !errors.Is(err, project.ErrVMNotCreated) {
		t.Errorf("not created: %v", err)
	}
}

func TestConfig(t *testing.T) {
	h, server := windows(t, "vagrant", "")
	h.OK(ConfigCommand(h.Registry))
	want := "Host default\n  HostName 127.0.0.1\n  User vagrant\n  Password vagrant\n  Port " +
		strconv.Itoa(server.Port) + "\n  RDPHostName 127.0.0.1\n  RDPPort 33389\n  RDPUser vagrant\n" +
		"  RDPPassword vagrant\n\n"
	if got := h.Stdout.String(); got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
	if len(server.Commands()) != 0 {
		t.Error("asked the machine")
	}
}

// A password of one's own is masked, as everything vgo treats as secret.
func TestConfigMasksThePassword(t *testing.T) {
	h, _ := windows(t, "hunter2x", `c.winrm.password = "hunter2x"`)
	h.OK(ConfigCommand(h.Registry), "--host", "win")
	got := h.Stdout.String()
	if strings.Contains(got, "hunter2x") || !strings.Contains(got, "Host win\n") ||
		!strings.Contains(got, "  Password *****\n") {
		t.Errorf("got %q", got)
	}
	h.Expect("shown as *****")
}

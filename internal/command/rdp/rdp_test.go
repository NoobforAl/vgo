package rdp

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/winrmfake"
)

// noSSH is the connector of machines that are not reached with WinRM, which the
// tests do not have.
func noSSH(core.MachineContext, func(context.Context) (*core.SSHInfo, error)) (core.Communicator, error) {
	return nil, errors.New("not used")
}

func windows(t *testing.T, lines string, extra ...core.ForwardedPort) (*harness.Harness, *winrmfake.Recorder) {
	t.Helper()
	server := winrmfake.Start(t, winrmfake.Options{User: "vagrant", Password: "vagrant"})
	h := harness.New(t, winrmfake.Vagrantfile(lines))
	h.World.SetPorts(append([]core.ForwardedPort{{Guest: 5985, Host: server.Port}}, extra...)...)
	h.OK(up.Command(h.Registry))
	runner := &winrmfake.Recorder{}
	h.Runner, h.OS = runner, "windows"
	return h, runner
}

func TestStartsTheClient(t *testing.T) {
	h, runner := windows(t, `c.rdp.username = "admin"`, core.ForwardedPort{Guest: 3389, Host: 33389})
	h.OK(Command(h.Registry, noSSH), "--", "/f")
	h.Expect("Address: 127.0.0.1:33389", "Username: admin", "cmdkey /delete:127.0.0.1:33389")
	calls := runner.Calls()
	if len(calls) != 2 {
		t.Fatalf("started %+v", calls)
	}
	if calls[0].Path != "cmdkey" || calls[0].Detach ||
		!slices.Equal(calls[0].Args, []string{"/add:127.0.0.1:33389", "/user:admin", "/pass:vagrant"}) {
		t.Errorf("cmdkey %q", calls[0].Args)
	}
	if calls[1].Path != "mstsc" || !calls[1].Detach || !slices.Equal(calls[1].Args, []string{"/f", "/v:127.0.0.1:33389"}) {
		t.Errorf("mstsc %+v", calls[1])
	}
}

func TestNoPort(t *testing.T) {
	h, runner := windows(t, "")
	if _, err := h.Run(Command(h.Registry, noSSH)); !errors.Is(err, errUndetected) {
		t.Errorf("got %v", err)
	}
	if len(runner.Calls()) != 0 {
		t.Errorf("started %+v", runner.Calls())
	}
}

func TestOtherHost(t *testing.T) {
	h, runner := windows(t, "", core.ForwardedPort{Guest: 3389, Host: 33389})
	h.OS = "linux"
	_, err := h.Run(Command(h.Registry, noSSH))
	if !errors.Is(err, errHostUnsupported) || len(runner.Calls()) != 0 {
		t.Errorf("got %v", err)
	}
}

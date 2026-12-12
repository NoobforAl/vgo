package port

import (
	"errors"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/halt"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

func running(t *testing.T) *harness.Harness {
	t.Helper()
	h := harness.New(t, harness.Single)
	h.World.SetPorts(core.ForwardedPort{Guest: 22, Host: 2222}, core.ForwardedPort{Guest: 80, Host: 8080})
	h.OK(up.Command(h.Registry))
	return h
}

func TestPort(t *testing.T) {
	h := running(t)
	h.OK(Command(h.Registry))
	h.Expect("forwarded ports for the machine are listed below",
		"    22 (guest) => 2222 (host)", "    80 (guest) => 8080 (host)")
	for _, record := range []string{"forwarded_port,22,2222", "forwarded_port,80,8080"} {
		found := false
		for _, m := range h.UI.Messages() {
			found = found || (m.Kind == "machine" && m.Target == "default" && m.Text == record)
		}
		if !found {
			t.Errorf("no record %q for the machine", record)
		}
	}
}

func TestPortGuest(t *testing.T) {
	h := running(t)
	h.OK(Command(h.Registry), "--guest", "80")
	if got := h.UI.Text("info"); got != "8080" {
		t.Errorf("output %q, want only the host port", got)
	}
	code, err := h.Run(Command(h.Registry), "--guest", "443")
	if code != 1 || err != nil {
		t.Errorf("exit %d, error %v", code, err)
	}
	h.Expect("not currently mapping port 443")
}

func TestPortNone(t *testing.T) {
	for name, prepare := range map[string]func(*testing.T) *harness.Harness{
		"not created": func(t *testing.T) *harness.Harness { return harness.New(t, harness.Single) },
		"halted": func(t *testing.T) *harness.Harness {
			h := running(t)
			h.OK(halt.Command(h.Registry))
			return h
		},
		"no rules": func(t *testing.T) *harness.Harness {
			h := harness.New(t, harness.Single)
			h.OK(up.Command(h.Registry))
			return h
		},
	} {
		h := prepare(t)
		h.OK(Command(h.Registry), "--guest", "22")
		if !strings.Contains(h.UI.Text(), "there are no forwarded ports") {
			t.Errorf("%s: %s", name, h.UI.Text())
		}
	}
}

// Single falls back to the primary machine.
func TestPortPrimary(t *testing.T) {
	h := harness.New(t, harness.Multi)
	h.World.SetPorts(core.ForwardedPort{Guest: 22, Host: 2200})
	h.OK(up.Command(h.Registry))
	h.OK(Command(h.Registry))
	for _, m := range h.UI.Messages() {
		if strings.HasPrefix(m.Text, "forwarded_port") && m.Target != "db" {
			t.Errorf("asked %s, want the primary", m.Target)
		}
	}
	h.Expect("2200 (host)")
}

func TestPortUnsupported(t *testing.T) {
	h := harness.New(t, harness.Single)
	d := h.World.Descriptor("fake")
	inner := d.New
	d.New = func(m core.MachineContext) (core.Provider, error) {
		p, err := inner(m)
		// Only the methods of core.Provider are left.
		return struct{ core.Provider }{p}, err
	}
	r := &plugin.Registry{}
	if err := r.RegisterProvider(d); err != nil {
		t.Fatal(err)
	}
	code, err := h.Run(Command(r))
	if code != 1 || err != nil {
		t.Errorf("exit %d, error %v", code, err)
	}
	if got := h.UI.Text("error"); !strings.Contains(got, "fake provider does not support listing forwarded ports") {
		t.Errorf("error output %q", got)
	}
	if _, err := h.Run(Command(r), "nope"); !errors.Is(err, core.ErrMachineNotFound) {
		t.Errorf("unknown machine: %v", err)
	}
}

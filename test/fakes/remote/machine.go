package remote

import (
	"context"
	"testing"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

// Machine loads the project of a harness and returns its first machine with the
// provider, with what it says.
func Machine(t testing.TB, h *harness.Harness, provider string) (*core.Machine, *uitest.Recorder) {
	t.Helper()
	said := &uitest.Recorder{}
	inv := &cli.Invocation{UI: said, Platform: h.Platform(), Scrubber: h.Scrubber, Runner: h.Runner, PluginTypes: h.PluginTypes}
	p, err := project.Open(inv, h.Registry)
	if err != nil {
		t.Fatal(err)
	}
	m, err := p.Machine(context.Background(), p.MachineNames()[0], provider)
	if err != nil {
		t.Fatal(err)
	}
	return m, said
}

// Connect returns c for every machine.
func Connect(c *Communicator) project.Connector {
	return func(core.MachineContext, func(context.Context) (*core.SSHInfo, error)) (core.Communicator, error) {
		return c, nil
	}
}

// Detect returns g for every machine.
func Detect(g core.Guest) project.GuestDetector {
	return func(context.Context, core.Communicator, string) (core.Guest, error) { return g, nil }
}

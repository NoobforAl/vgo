package suspend

import (
	"context"
	"errors"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

func states(h *harness.Harness) []core.StateID {
	var out []core.StateID
	for _, s := range h.World.Machines() {
		out = append(out, s)
	}
	return out
}

func TestSuspend(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(up.Command(h.Registry))
	h.OK(Command(h.Registry))
	if got := states(h); len(got) != 1 || got[0] != fakes.Saved {
		t.Errorf("states: %v", got)
	}
}

func TestSuspendNotCreated(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(Command(h.Registry))
	h.Expect("VM not created. Moving on...")
	if _, ran := h.World.Told("default", "suspend"); ran {
		t.Error("the suspend action ran")
	}
}

func TestSuspendAllGlobal(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.Env["VGO_HOME"] = t.TempDir()
	h.OK(up.Command(h.Registry))
	h.Root = t.TempDir()
	h.Write("Vagrantfile", harness.Multi)
	h.OK(up.Command(h.Registry))

	// From a directory that is no project.
	h.Root = t.TempDir()
	h.OK(Command(h.Registry), "--all-global")
	got := states(h)
	if len(got) != 3 {
		t.Fatalf("states: %v", got)
	}
	for _, s := range got {
		if s != fakes.Saved {
			t.Errorf("states: %v", got)
		}
	}
}

func TestSuspendAllGlobalRefusesNames(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(up.Command(h.Registry))
	if _, err := h.Run(Command(h.Registry), "-a", "default"); !errors.Is(err, errAllArguments) {
		t.Errorf("error %v", err)
	}
	if got := states(h); got[0] != fakes.Running {
		t.Errorf("states: %v", got)
	}
}

// With nothing in the index, "all" is nothing and not the project here.
func TestSuspendAllGlobalWithAnEmptyIndex(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(Command(h.Registry), "-a")
	h.Expect("the global index is empty")

	h.Root = t.TempDir()
	h.OK(Command(h.Registry), "-a")
	if _, err := h.Run(Command(h.Registry)); !errors.Is(err, load.ErrNoEnvironment) {
		t.Errorf("without -a: %v", err)
	}
}

func TestSuspendUnsupported(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(up.Command(h.Registry))
	plain := h.World.Descriptor("fake")
	inner := plain.New
	plain.New = func(m core.MachineContext) (core.Provider, error) {
		p, err := inner(m)
		return limited{p}, err
	}
	_, err := h.Run(Command(registryOf(t, plain)))
	if !errors.Is(err, core.ErrUnsupportedAction) {
		t.Errorf("error %v", err)
	}
}

// limited is a provider that can only say what its machine is doing.
type limited struct{ core.Provider }

func (limited) Action(action.Name) (action.Chain, bool) { return nil, false }
func (l limited) State(ctx context.Context) (core.State, error) {
	return l.Provider.State(ctx) //nolint:wrapcheck // a test
}

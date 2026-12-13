package verify

import (
	"context"
	"errors"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
	"github.com/NoobforAl/vgo/test/fakes"
)

// TestWhatTheCoreWritesVerifies checks that the core and verify agree on what is
// on disk, through a whole lifecycle.
func TestWhatTheCoreWritesVerifies(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	world := &fakes.World{}
	registry := &plugin.Registry{}
	f.must(registry.RegisterProvider(world.Descriptor("fake")))

	// A new environment for every action, as every run of vgo has.
	machine := func() *core.Machine {
		t.Helper()
		loaded, err := load.Load(f.p, config.PluginTypes{})
		f.must(err)
		home, err := state.NewHome(f.p)
		f.must(err)
		project, err := state.NewProject(f.p, loaded.Root)
		f.must(err)
		env, err := core.NewEnvironment(core.Options{
			Project: loaded, Home: home, State: project,
			Registry: registry, UI: &uitest.Recorder{}, Platform: f.p,
		})
		f.must(err)
		m, err := env.Machine(ctx, "default", "fake")
		f.must(err)
		return m
	}
	verified := func(after string) {
		t.Helper()
		for _, sub := range []string{"project", "state"} {
			if code, out, err := f.run(sub); code != 0 || err != nil || out != "Verified: no problems found." {
				t.Errorf("after %s, verify %s: %d %v %q", after, sub, code, err, out)
			}
		}
	}
	entries := func() int {
		t.Helper()
		home, err := state.NewHome(f.p)
		f.must(err)
		list, err := home.Index().List()
		f.must(err)
		return len(list)
	}

	boom := errors.New("boom")
	world.Inject("default", fakes.StepReady, fakes.Fault{Err: boom})
	if err := machine().Action(ctx, "up"); !errors.Is(err, boom) {
		t.Fatalf("up: %v", err)
	}
	verified("a failed up")
	if n := entries(); n != 0 || len(world.Machines()) != 0 {
		t.Errorf("a failed up left %d entries and %v", n, world.Machines())
	}

	world.Inject("default", fakes.StepReady, fakes.Fault{})
	for _, step := range []struct {
		action   string
		machines int
	}{{"up", 1}, {"halt", 1}, {"destroy", 0}} {
		f.must(machine().Action(ctx, action.Name(step.action)))
		verified(step.action)
		if n := entries(); n != step.machines || len(world.Machines()) != step.machines {
			t.Errorf("after %s: %d entries, %v", step.action, n, world.Machines())
		}
	}
}

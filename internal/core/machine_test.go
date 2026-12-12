package core_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/test/fakes"
)

func actionName(s string) action.Name { return action.Name(s) }

var errBoom = errors.New("boom")

func TestUpHaltDestroy(t *testing.T) {
	f := newFixture(t, single)
	e := f.open()
	m := f.machine(e, "default")
	f.assertState(m, core.StateNotCreated)

	f.do(m, "up")
	f.assertState(m, fakes.Running)
	if uid, err := m.Data().ReadFile("creator_uid"); err != nil || len(uid) == 0 {
		t.Errorf("creator_uid %q, %v", uid, err)
	}
	if info, err := m.Provider().SSHInfo(t.Context()); err != nil || info == nil {
		t.Errorf("SSH info %+v, %v", info, err)
	}
	first := m.IndexID()

	f.do(m, "halt")
	f.assertState(m, fakes.PowerOff)
	f.do(m, "up")
	f.assertState(m, fakes.Running)
	if m.IndexID() != first {
		t.Errorf("the index ID changed from %s to %s", first, m.IndexID())
	}
	changes := f.world.IDChanges("default")

	f.do(m, "destroy")
	f.assertState(m, core.StateNotCreated)
	if f.world.IDChanges("default") != changes+1 || changes != 1 {
		t.Errorf("ID changes: %d after up, %d after destroy", changes, f.world.IDChanges("default"))
	}
	f.do(m, "destroy") // nothing is left to do, and that is no error
	f.assertState(m, core.StateNotCreated)

	var records []string
	for _, msg := range f.ui.Messages() {
		if msg.Kind == "machine" && msg.Target == "default" {
			records = append(records, msg.Text)
		}
	}
	want := []string{"metadata,provider,fake", "action,up,start", "action,up,end", "action,halt,start"}
	if len(records) < len(want) || !slices.Equal(records[:len(want)], want) {
		t.Errorf("machine records %q", records)
	}
}

func TestCreatingAndAskingWritesNothing(t *testing.T) {
	f := newFixture(t, multi)
	before := f.tree()
	e := f.open()
	machines, err := e.Targets(t.Context(), nil, core.TargetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range machines {
		f.assertState(m, core.StateNotCreated)
	}
	if after := f.tree(); !slices.Equal(before, after) {
		t.Errorf("files before %q, after %q", before, after)
	}
}

func TestFailedUpRollsBack(t *testing.T) {
	all := "fake.validate, fake.import, fake.boot, fake.ready, " +
		"recover fake.ready, recover fake.boot, recover fake.import, recover fake.validate"
	tests := []struct {
		name  string
		step  string
		fault fakes.Fault
		log   string
	}{
		{"error at the end", fakes.StepReady, fakes.Fault{Err: errBoom}, all},
		{"panic at the end", fakes.StepReady, fakes.Fault{Panic: errBoom}, all},
		{
			"error while the machine is new", fakes.StepImport, fakes.Fault{Err: errBoom},
			"fake.validate, fake.import, recover fake.import, recover fake.validate",
		},
		{"error before anything", fakes.StepValidate, fakes.Fault{Err: errBoom}, "fake.validate, recover fake.validate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, single)
			f.world.Inject("", tt.step, tt.fault)
			m := f.machine(f.open(), "default")
			if err := m.Action(t.Context(), "up"); !errors.Is(err, errBoom) {
				t.Fatalf("got %v", err)
			}
			if got := f.log(); got != tt.log {
				t.Errorf("log %s", got)
			}
			f.assertState(m, core.StateNotCreated)

			// The machine is not left locked.
			f.world.Inject("", tt.step, fakes.Fault{})
			f.do(m, "up")
			f.assertState(m, fakes.Running)
		})
	}
}

func TestFailureKeepsWhatWasThereBefore(t *testing.T) {
	f := newFixture(t, single)
	m := f.machine(f.open(), "default")
	f.do(m, "up")
	id := m.ID()

	f.world.Inject("", fakes.StepReady, fakes.Fault{Err: errBoom})
	if err := m.Action(t.Context(), "up"); !errors.Is(err, errBoom) {
		t.Fatalf("got %v", err)
	}
	f.assertState(m, fakes.Running)

	f.world.Inject("", fakes.StepHalted, fakes.Fault{Err: errBoom})
	if err := m.Action(t.Context(), "halt"); !errors.Is(err, errBoom) {
		t.Fatalf("got %v", err)
	}
	f.assertState(m, fakes.Running)
	if m.ID() != id {
		t.Errorf("ID %q, was %q", m.ID(), id)
	}

	// The machine is gone although destroy failed afterwards.
	f.world.Inject("", fakes.StepDelete, fakes.Fault{Err: errBoom})
	if err := m.Action(t.Context(), "destroy"); !errors.Is(err, errBoom) {
		t.Fatalf("got %v", err)
	}
	f.assertState(m, core.StateNotCreated)
}

func TestInterrupts(t *testing.T) {
	rolledBack := "fake.validate, fake.import, fake.boot, " +
		"recover fake.boot, recover fake.import, recover fake.validate"
	tests := []struct {
		name string
		stop func(f *fixture, cancel context.CancelFunc, g *fakes.Gate)
	}{
		{"first: the step finishes", func(f *fixture, _ context.CancelFunc, g *fakes.Gate) {
			close(f.interrupt)
			g.Release()
		}},
		{"second: the step is aborted", func(_ *fixture, cancel context.CancelFunc, _ *fakes.Gate) { cancel() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, single)
			gate := fakes.NewGate()
			f.world.Inject("", fakes.StepBoot, fakes.Fault{Gate: gate})
			m := f.machine(f.open(), "default")

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error)
			go func() { done <- m.Action(ctx, "up") }()
			<-gate.Reached()
			tt.stop(f, cancel, gate)

			err := <-done
			if !errors.Is(err, action.ErrInterrupted) || apperr.Class(err) != "Vagrant::Errors::VagrantInterrupt" {
				t.Fatalf("got %v", err)
			}
			if got := f.log(); got != rolledBack {
				t.Errorf("log %s", got)
			}
			f.assertState(m, core.StateNotCreated)
		})
	}
}

func TestInterruptedBeforeTheStart(t *testing.T) {
	f := newFixture(t, single)
	m := f.machine(f.open(), "default")
	before := f.tree()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.Action(ctx, "up"); !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("cancelled: %v", err)
	}
	close(f.interrupt)
	if err := m.Action(t.Context(), "up"); !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("interrupted: %v", err)
	}
	if after := f.tree(); !slices.Equal(before, after) || f.log() != "" {
		t.Errorf("something happened: %q, %s", after, f.log())
	}
}

func TestSecondActionOnAMachineIsRefused(t *testing.T) {
	f := newFixture(t, multi)
	gate := fakes.NewGate()
	f.world.Inject("db", fakes.StepImport, fakes.Fault{Gate: gate})
	e := f.open()
	db := f.machine(e, "db")

	done := make(chan error)
	go func() { done <- db.Action(t.Context(), "up") }()
	<-gate.Reached()

	// The same machine value, and one of another run of vgo.
	for _, m := range []*core.Machine{db, f.machine(f.open(), "db")} {
		err := m.Action(t.Context(), "destroy")
		if !errors.Is(err, state.ErrMachineActionLocked) ||
			apperr.Class(err) != "Vagrant::Errors::MachineActionLockedError" ||
			!strings.Contains(err.Error(), "'destroy'") || !strings.Contains(err.Error(), "'db'") {
			t.Errorf("got %v", err)
		}
		// Asking for the state is still possible.
		if _, err := m.State(t.Context()); err != nil {
			t.Error(err)
		}
	}
	f.do(f.machine(e, "web1"), "up") // another machine is not held

	gate.Release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	f.assertState(db, fakes.Running)
	f.do(db, "destroy")
}

// Asking for states while actions run must neither make them fail nor bring back
// what a destroy removed.
func TestStateDuringActions(t *testing.T) {
	f := newFixture(t, single)
	actor := f.machine(f.open(), "default")
	reader := f.machine(f.open(), "default")

	stop := make(chan struct{})
	done := make(chan error)
	for range 3 {
		go func() {
			for {
				select {
				case <-stop:
					done <- nil
					return
				default:
				}
				if _, err := reader.State(t.Context()); err != nil {
					done <- err
					return
				}
			}
		}()
	}
	for range 10 {
		f.do(actor, "up")
		f.do(actor, "halt")
		f.do(actor, "destroy")
	}
	close(stop)
	for range 3 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if entries := f.index(); len(entries) != 0 {
		t.Errorf("index entries after destroy: %+v", entries)
	}
	f.assertState(actor, core.StateNotCreated)
}

func TestUnsupportedAction(t *testing.T) {
	f := newFixture(t, single)
	err := f.machine(f.open(), "default").Action(t.Context(), "suspend")
	if !errors.Is(err, core.ErrUnsupportedAction) ||
		apperr.Class(err) != "Vagrant::Errors::UnimplementedProviderAction" ||
		!strings.Contains(err.Error(), "'suspend'") || !strings.Contains(err.Error(), "'fake'") {
		t.Errorf("got %v", err)
	}
}

func TestSetupReachesTheSteps(t *testing.T) {
	f := newFixture(t, single)
	key := action.NewKey[string]()
	var seen string
	var machine *core.Machine
	err := f.registry.RegisterHook(plugin.Hook{Name: "watch", Add: func(h *action.Hooks) {
		h.Before(fakes.StepBoot, action.Step{ID: "watch", New: func() action.Middleware {
			return watch(func(r *action.Run) {
				seen, _ = key.Get(r)
				machine, _ = core.MachineKey.Get(r)
			})
		}})
		h.After("fake.absent", action.Step{ID: "lost"})
	}})
	if err != nil {
		t.Fatal(err)
	}
	m := f.machine(f.open(), "default")
	if err := m.Action(t.Context(), "up", func(r *action.Run) { key.Set(r, "forced") }); err != nil {
		t.Fatal(err)
	}
	if seen != "forced" || machine != m {
		t.Errorf("seen %q, machine %v", seen, machine)
	}
	if warning := f.ui.Text("warn"); !strings.Contains(warning, "fake.absent") {
		t.Errorf("the hook without a step was not reported: %q", warning)
	}
}

type watch func(r *action.Run)

func (w watch) Call(ctx context.Context, r *action.Run, next action.Next) error {
	w(r)
	return next(ctx)
}

func TestMachineRemovedBehindOurBack(t *testing.T) {
	f := newFixture(t, single)
	m := f.machine(f.open(), "default")
	f.do(m, "up")
	old := m.ID()
	f.world.Set(old, core.StateNotCreated)

	// Looking does not wipe anything.
	st, err := f.machine(f.open(), "default").State(t.Context())
	if err != nil || st.ID != core.StateNotCreated {
		t.Fatalf("%v, %v", st, err)
	}
	if id, err := m.Data().ID(); err != nil || id != old {
		t.Fatalf("ID %q, %v", id, err)
	}
	if entries := f.index(); len(entries) != 1 || entries[0].State != "not created" {
		t.Errorf("index %+v", entries)
	}

	// An action does, before its steps run.
	f.do(m, "halt")
	f.assertState(m, core.StateNotCreated)
	f.do(m, "up")
	f.assertState(m, fakes.Running)
	if m.ID() == old {
		t.Error("the old ID came back")
	}
}

func TestStateKeepsTheIndexCurrent(t *testing.T) {
	f := newFixture(t, single)
	m := f.machine(f.open(), "default")
	f.do(m, "up")

	f.world.Set(m.ID(), fakes.PowerOff)
	f.assertState(m, fakes.PowerOff)

	// A lost entry comes back under the same ID.
	home, err := state.NewHome(f.platform())
	if err != nil {
		t.Fatal(err)
	}
	id := m.IndexID()
	if err := home.Index().Delete(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	f.assertState(m, fakes.PowerOff)
	if m.IndexID() != id {
		t.Errorf("index ID %s, was %s", m.IndexID(), id)
	}

	// So does a lost index_uuid file, without a second entry.
	if err := m.Data().RemoveFile("index_uuid"); err != nil {
		t.Fatal(err)
	}
	other := f.machine(f.open(), "default")
	f.do(other, "halt")
	f.assertState(other, fakes.PowerOff)
	if other.IndexID() != id {
		t.Errorf("index ID %s, was %s", other.IndexID(), id)
	}
}

func TestChangesOfAnotherRunAreSeen(t *testing.T) {
	f := newFixture(t, single)
	mine := f.machine(f.open(), "default")
	theirs := f.machine(f.open(), "default")
	f.do(theirs, "up")
	changes := f.world.IDChanges("default")

	f.do(mine, "halt")
	f.assertState(mine, fakes.PowerOff)
	if mine.ID() != theirs.ID() || f.world.IDChanges("default") != changes+1 {
		t.Errorf("ID %q and %q, %d changes", mine.ID(), theirs.ID(), f.world.IDChanges("default")-changes)
	}
}

func TestStateErrorsAreReported(t *testing.T) {
	f := newFixture(t, single)
	m := f.machine(f.open(), "default")
	f.world.Inject("", fakes.StepState, fakes.Fault{Err: errBoom})
	if _, err := m.State(t.Context()); !errors.Is(err, errBoom) {
		t.Errorf("state: %v", err)
	}
	if err := m.Action(t.Context(), "up"); !errors.Is(err, errBoom) || f.log() != "" {
		t.Errorf("up: %v, log %s", err, f.log())
	}

	// The provider stops answering while the action runs.
	f.world.Inject("", fakes.StepState, fakes.Fault{})
	gate := fakes.NewGate()
	f.world.Inject("", fakes.StepReady, fakes.Fault{Gate: gate})
	done := make(chan error)
	go func() { done <- m.Action(t.Context(), "up") }()
	<-gate.Reached()
	f.world.Inject("", fakes.StepState, fakes.Fault{Err: errBoom})
	gate.Release()
	if err := <-done; !errors.Is(err, errBoom) {
		t.Errorf("a failed refresh: %v", err)
	}
}

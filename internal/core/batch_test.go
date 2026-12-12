package core_test

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes"
)

func up(ctx context.Context, m *core.Machine) error { return m.Action(ctx, "up") }

// batchFixture has three machines of a provider that may run in parallel.
func batchFixture(t *testing.T, parallel bool) (*fixture, *core.Environment, []*core.Machine) {
	t.Helper()
	world := &fakes.World{}
	d := world.Descriptor("fake")
	d.Parallel = parallel
	f := newFixture(t, multi, d)
	f.world = world
	e := f.open()
	machines, err := e.Targets(t.Context(), nil, core.TargetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return f, e, machines
}

func TestParallelBatch(t *testing.T) {
	f, e, machines := batchFixture(t, true)
	gates := map[string]*fakes.Gate{}
	for _, m := range machines {
		gates[m.Name()] = fakes.NewGate()
		f.world.Inject(m.Name(), fakes.StepBoot, fakes.Fault{Gate: gates[m.Name()]})
	}
	done := make(chan error)
	go func() { done <- e.RunBatch(t.Context(), machines, true, up) }()
	// All three are inside their action at once, or this never ends.
	for _, g := range gates {
		<-g.Reached()
	}
	for _, g := range gates {
		g.Release()
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, m := range machines {
		st, err := m.State(t.Context())
		if err != nil || st.ID != fakes.Running {
			t.Errorf("%s: %v, %v", m.Name(), st, err)
		}
	}
	if n := len(f.index()); n != 3 {
		t.Errorf("%d index entries", n)
	}
	if err := e.RunBatch(t.Context(), machines, true, func(ctx context.Context, m *core.Machine) error {
		m.UI().Info("going")
		return m.Action(ctx, "destroy")
	}); err != nil {
		t.Fatal(err)
	}
	if len(f.index()) != 0 || len(f.world.Machines()) != 0 {
		t.Errorf("left: %+v, %v", f.index(), f.world.Machines())
	}
	targets := map[string]bool{}
	for _, msg := range f.ui.Messages() {
		if msg.Text == "going" {
			targets[msg.Target] = true
		}
	}
	if len(targets) != 3 {
		t.Errorf("messages of %v", targets)
	}
}

func TestParallelBatchReportsEveryFailure(t *testing.T) {
	f, e, machines := batchFixture(t, true)
	f.world.Inject("web1", fakes.StepReady, fakes.Fault{Err: errBoom})
	f.world.Inject("web2", fakes.StepReady, fakes.Fault{Err: apperr.New("odd", "a known problem")})

	err := e.RunBatch(t.Context(), machines, true, up)

	batch, ok := errors.AsType[*core.BatchError](err)
	if !ok || len(batch.Failures) != 2 || batch.Failures[0].Machine != "web1" || batch.Failures[1].Machine != "web2" {
		t.Fatalf("got %#v", err)
	}
	if !errors.Is(err, core.ErrBatch) || !errors.Is(err, errBoom) ||
		apperr.Class(err) != "Vagrant::Errors::BatchMultiError" || apperr.ExitCode(err) != 1 {
		t.Errorf("got %v, class %s", err, apperr.Class(err))
	}
	for _, part := range []string{
		"multiple actions in parallel", "unexpected error", "'web1' machine", "boom",
		"on the 'web2'\nmachine. Please handle", "a known problem",
	} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("no %q in:\n%s", part, err)
		}
	}
	notified := 0
	for _, msg := range f.ui.Messages() {
		if msg.Kind == "error" && strings.Contains(msg.Text, "after all tasks complete") {
			notified++
		}
	}
	if notified != 2 {
		t.Errorf("%d early notices", notified)
	}
	// The one that succeeded stays.
	if n := len(f.world.Machines()); n != 1 || len(f.index()) != 1 {
		t.Errorf("%d machines, index %+v", n, f.index())
	}
}

func TestPanicInAParallelBatch(t *testing.T) {
	_, e, machines := batchFixture(t, true)
	err := e.RunBatch(t.Context(), machines, true, func(_ context.Context, m *core.Machine) error {
		if m.Name() == "db" {
			panic("broken command")
		}
		return nil
	})
	batch, ok := errors.AsType[*core.BatchError](err)
	if !ok || len(batch.Failures) != 1 || !strings.Contains(err.Error(), "broken command") {
		t.Errorf("got %v", err)
	}
}

func TestSerialBatch(t *testing.T) {
	tests := []struct {
		name             string
		parallelProvider bool
		allow            bool
		env              map[string]string
	}{
		{name: "the provider cannot", parallelProvider: false, allow: true},
		{name: "the command does not", parallelProvider: true, allow: false},
		{name: "turned off", parallelProvider: true, allow: true, env: map[string]string{"VAGRANT_NO_PARALLEL": ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _, _ := batchFixture(t, tt.parallelProvider)
			maps.Copy(f.env, tt.env)
			e := f.open()
			machines, err := e.Targets(t.Context(), nil, core.TargetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			f.world.Inject("db", fakes.StepReady, fakes.Fault{Err: errBoom})
			// Serial calls never overlap, so this needs no lock; the race
			// detector checks that.
			var ran []string
			err = e.RunBatch(t.Context(), machines, tt.allow, func(ctx context.Context, m *core.Machine) error {
				ran = append(ran, m.Name())
				return up(ctx, m)
			})
			if _, wrapped := errors.AsType[*core.BatchError](err); wrapped || !errors.Is(err, errBoom) {
				t.Errorf("got %v", err)
			}
			if got := strings.Join(ran, " "); got != "web1 db" {
				t.Errorf("ran %q", got)
			}
		})
	}
}

func TestSerialBatchStopsOnInterrupt(t *testing.T) {
	f, e, machines := batchFixture(t, false)
	calls := 0
	err := e.RunBatch(t.Context(), machines, true, func(context.Context, *core.Machine) error {
		calls++
		close(f.interrupt)
		return nil
	})
	if !errors.Is(err, action.ErrInterrupted) || calls != 1 {
		t.Errorf("%d calls, %v", calls, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f.interrupt = make(chan struct{})
	err = f.open().RunBatch(ctx, machines, false, up)
	if !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("cancelled: %v", err)
	}
}

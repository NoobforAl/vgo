package action_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

// logKey holds the trace of a run.
var logKey = action.NewKey[[]string]()

func note(r *action.Run, s string) {
	l, _ := logKey.Get(r)
	logKey.Set(r, append(l, s))
}

func trace(r *action.Run) string {
	l, _ := logKey.Get(r)
	return strings.Join(l, " ")
}

// probe records "+id" going in, "-id" coming out and "~id" on recovery.
type probe struct {
	id      string
	before  func(ctx context.Context, r *action.Run) error
	after   func(ctx context.Context, r *action.Run) error
	recover func(ctx context.Context, r *action.Run, cause error)
}

func (p probe) Call(ctx context.Context, r *action.Run, next action.Next) error {
	note(r, "+"+p.id)
	if p.before != nil {
		if err := p.before(ctx, r); err != nil {
			return err
		}
	}
	if err := next(ctx); err != nil {
		return err
	}
	note(r, "-"+p.id)
	if p.after != nil {
		return p.after(ctx, r)
	}
	return nil
}

func (p probe) Recover(ctx context.Context, r *action.Run, cause error) {
	note(r, "~"+p.id)
	if p.recover != nil {
		p.recover(ctx, r, cause)
	}
}

func step(p probe) action.Step {
	return action.Step{ID: p.id, New: func() action.Middleware { return p }}
}

func steps(ids ...string) action.Chain {
	c := make(action.Chain, 0, len(ids))
	for _, id := range ids {
		c = append(c, step(probe{id: id}))
	}
	return c
}

type end struct{ id string }

func (e end) Call(_ context.Context, r *action.Run, _ action.Next) error {
	note(r, e.id)
	return nil
}

func branch(id string, b action.Branch) action.Step {
	return action.Step{ID: id, New: func() action.Middleware { c := b; return &c }}
}

var errBoom = errors.New("boom")

func fail(context.Context, *action.Run) error { return errBoom }

func run(t *testing.T, rn action.Runner, c action.Chain) (string, error) {
	t.Helper()
	r := &action.Run{Action: "up", UI: &uitest.Recorder{}}
	err := rn.Run(t.Context(), r, c)
	return trace(r), err
}

func want(t *testing.T, got, expected string) {
	t.Helper()
	if got != expected {
		t.Errorf("trace\n got: %s\nwant: %s", got, expected)
	}
}

func TestTwoPhaseOrder(t *testing.T) {
	got, err := run(t, action.Runner{}, steps("a", "b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	want(t, got, "+a +b +c -c -b -a")
}

func TestStepThatDoesNotCallNextEndsChain(t *testing.T) {
	c := slices.Concat(steps("a"), action.Chain{{ID: "end", New: func() action.Middleware { return end{"end"} }}}, steps("never"))
	got, err := run(t, action.Runner{}, c)
	if err != nil {
		t.Fatal(err)
	}
	want(t, got, "+a end -a")
}

func TestRollbackBeforeNext(t *testing.T) {
	var causes []error
	a := probe{id: "a", recover: func(_ context.Context, _ *action.Run, cause error) { causes = append(causes, cause) }}
	c := action.Chain{step(a), step(probe{id: "b"}), step(probe{id: "c", before: fail}), step(probe{id: "never"})}
	got, err := run(t, action.Runner{}, c)
	if !errors.Is(err, errBoom) {
		t.Fatalf("err = %v", err)
	}
	want(t, got, "+a +b +c ~c ~b ~a")
	if len(causes) != 1 || !errors.Is(causes[0], errBoom) {
		t.Errorf("causes = %v", causes)
	}
}

func TestRollbackIncludesFinishedSteps(t *testing.T) {
	c := action.Chain{step(probe{id: "a"}), step(probe{id: "b", after: fail}), step(probe{id: "c"})}
	got, err := run(t, action.Runner{}, c)
	if !errors.Is(err, errBoom) {
		t.Fatalf("err = %v", err)
	}
	want(t, got, "+a +b +c -c -b ~c ~b ~a")
}

type swallow struct{}

func (swallow) Call(ctx context.Context, _ *action.Run, next action.Next) error {
	_ = next(ctx)
	return nil
}

func TestHandledErrorIsNotRecovered(t *testing.T) {
	c := action.Chain{{ID: "s", New: func() action.Middleware { return swallow{} }}, step(probe{id: "a", before: fail})}
	got, err := run(t, action.Runner{}, c)
	if err != nil {
		t.Fatal(err)
	}
	want(t, got, "+a")
}

func TestPanicInStep(t *testing.T) {
	p := probe{id: "b", before: func(context.Context, *action.Run) error { panic(errBoom) }}
	got, err := run(t, action.Runner{}, action.Chain{step(probe{id: "a"}), step(p)})
	want(t, got, "+a +b ~b ~a")
	pe, ok := errors.AsType[*action.PanicError](err)
	if !ok {
		t.Fatalf("err = %T %v", err, err)
	}
	if pe.Step != "b" || !bytes.Contains(pe.Stack, []byte("action_test.go")) {
		t.Errorf("step %q, stack:\n%s", pe.Step, pe.Stack)
	}
	if !errors.Is(err, errBoom) {
		t.Error("panic value is not reachable with errors.Is")
	}
}

func TestPanicInRecover(t *testing.T) {
	var log bytes.Buffer
	rec := &uitest.Recorder{}
	r := &action.Run{Action: "up", UI: rec}
	b := probe{id: "b", recover: func(context.Context, *action.Run, error) { panic("cleanup broke") }}
	rn := action.Runner{Logger: slog.New(slog.NewTextHandler(&log, nil))}
	err := rn.Run(t.Context(), r, action.Chain{step(probe{id: "a"}), step(b), step(probe{id: "c", before: fail})})
	if !errors.Is(err, errBoom) || err.Error() != "boom" {
		t.Fatalf("err = %v", err)
	}
	want(t, trace(r), "+a +b +c ~c ~b ~a")
	if got := rec.Text("error"); !strings.Contains(got, `"b"`) || !strings.Contains(got, "cleanup broke") {
		t.Errorf("reported: %q", got)
	}
	if !strings.Contains(log.String(), "action_test.go") {
		t.Errorf("no stack in log: %q", log.String())
	}
}

func checkInterrupted(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, action.ErrInterrupted) {
		t.Fatalf("err = %v, want interrupted", err)
	}
	if got := apperr.Class(err); got != "Vagrant::Errors::VagrantInterrupt" {
		t.Errorf("class = %s", got)
	}
}

func TestSoftInterruptFinishesStepAndRecovers(t *testing.T) {
	stop := make(chan struct{})
	b := probe{id: "b", before: func(ctx context.Context, r *action.Run) error {
		close(stop)
		<-action.Interrupted(ctx)
		if ctx.Err() != nil {
			t.Error("the first interrupt cancelled the step")
		}
		note(r, "b-done")
		return nil
	}}
	a := probe{id: "a", recover: func(ctx context.Context, _ *action.Run, _ error) {
		if action.Interrupted(ctx) != nil || ctx.Err() != nil {
			t.Error("Recover sees the interrupt")
		}
	}}
	got, err := run(t, action.Runner{Interrupt: stop}, action.Chain{step(a), step(b), step(probe{id: "never"})})
	checkInterrupted(t, err)
	want(t, got, "+a +b b-done ~b ~a")
}

func TestSoftInterruptDuringLastStep(t *testing.T) {
	stop := make(chan struct{})
	b := probe{id: "b", after: func(context.Context, *action.Run) error { close(stop); return nil }}
	got, err := run(t, action.Runner{Interrupt: stop}, action.Chain{step(probe{id: "a"}), step(b)})
	checkInterrupted(t, err)
	want(t, got, "+a +b -b ~b ~a")
}

func TestSoftInterruptKeepsStepError(t *testing.T) {
	stop := make(chan struct{})
	a := probe{id: "a", before: func(context.Context, *action.Run) error { close(stop); return errBoom }}
	_, err := run(t, action.Runner{Interrupt: stop}, action.Chain{step(a)})
	if !errors.Is(err, errBoom) || errors.Is(err, action.ErrInterrupted) {
		t.Fatalf("err = %v", err)
	}
}

func TestSwallowCannotEndInterrupt(t *testing.T) {
	stop := make(chan struct{})
	close(stop)
	c := action.Chain{{ID: "s", New: func() action.Middleware { return swallow{} }}, step(probe{id: "a"})}
	_, err := run(t, action.Runner{Interrupt: stop}, c)
	// The channel was already closed, so not even the first step runs.
	checkInterrupted(t, err)

	later := make(chan struct{})
	p := probe{id: "a", before: func(context.Context, *action.Run) error { close(later); return nil }}
	_, err = run(t, action.Runner{Interrupt: later}, action.Chain{c[0], step(p)})
	checkInterrupted(t, err)
}

func TestCancelAbortsRunningStep(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	go func() {
		<-started
		cancel()
	}()
	b := probe{id: "b", before: func(ctx context.Context, _ *action.Run) error {
		close(started)
		<-ctx.Done()
		return errors.New("program killed")
	}}
	a := probe{id: "a", recover: func(ctx context.Context, _ *action.Run, _ error) {
		if ctx.Err() != nil {
			t.Error("Recover got a cancelled context")
		}
	}}
	r := &action.Run{Action: "up"}
	err := action.Runner{}.Run(ctx, r, action.Chain{step(a), step(b)})
	checkInterrupted(t, err)
	if !strings.Contains(err.Error(), "program killed") {
		t.Errorf("cause lost: %v", err)
	}
	want(t, trace(r), "+a +b ~b ~a")
}

func TestCancelAtBoundary(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	a := probe{id: "a", before: func(context.Context, *action.Run) error { cancel(); return nil }}
	r := &action.Run{Action: "up"}
	err := action.Runner{}.Run(ctx, r, action.Chain{step(a), step(probe{id: "never"})})
	checkInterrupted(t, err)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	want(t, trace(r), "+a ~a")
}

func TestNestedRun(t *testing.T) {
	stop := make(chan struct{})
	var inner, cleanup string
	nest := probe{id: "nest", before: func(ctx context.Context, _ *action.Run) error {
		close(stop)
		var err error
		inner, err = runIn(ctx, steps("x"))
		return err
	}, recover: func(ctx context.Context, _ *action.Run, _ error) {
		var err error
		cleanup, err = runIn(ctx, steps("destroy"))
		if err != nil {
			t.Errorf("run during recovery: %v", err)
		}
	}}
	_, err := run(t, action.Runner{Interrupt: stop}, action.Chain{step(nest)})
	checkInterrupted(t, err)
	want(t, inner, "")
	want(t, cleanup, "+destroy -destroy")
}

func runIn(ctx context.Context, c action.Chain) (string, error) {
	r := &action.Run{Action: "destroy"}
	err := action.Runner{}.Run(ctx, r, c)
	return trace(r), err
}

var resultKey = action.NewKey[bool]()

func result(v bool) action.Step {
	return step(probe{id: "test", before: func(_ context.Context, r *action.Run) error {
		resultKey.Set(r, v)
		return nil
	}})
}

func cond(r *action.Run) bool {
	v, _ := resultKey.Get(r)
	return v
}

func TestBranchChoosesAndWrapsTheRest(t *testing.T) {
	for _, tc := range []struct {
		result bool
		trace  string
	}{
		{true, "+a +test -test +yes +z -z -yes -a"},
		{false, "+a +test -test +no +z -z -no -a"},
	} {
		b := branch("if", action.Branch{Test: action.Chain{result(tc.result)}, Cond: cond, Then: steps("yes"), Else: steps("no")})
		got, err := run(t, action.Runner{}, action.Chain{step(probe{id: "a"}), b, step(probe{id: "z"})})
		if err != nil {
			t.Fatal(err)
		}
		want(t, got, tc.trace)
	}
}

func TestBranchArmCanEndTheChain(t *testing.T) {
	b := branch("if", action.Branch{
		Test: action.Chain{result(true)},
		Cond: cond,
		Then: action.Chain{{ID: "stop", New: func() action.Middleware { return end{"stop"} }}},
	})
	got, err := run(t, action.Runner{}, action.Chain{b, step(probe{id: "never"})})
	if err != nil {
		t.Fatal(err)
	}
	want(t, got, "+test -test stop")
}

func TestNestedBranchRollback(t *testing.T) {
	inner := branch("inner", action.Branch{Test: steps("t2"), Cond: func(*action.Run) bool { return false }, Else: steps("e")})
	outer := branch("outer", action.Branch{
		Test: action.Chain{result(true)},
		Cond: cond,
		Then: action.Chain{step(probe{id: "y"}), inner},
	})
	c := action.Chain{step(probe{id: "a"}), outer, step(probe{id: "z", before: fail})}
	got, err := run(t, action.Runner{}, c)
	if !errors.Is(err, errBoom) {
		t.Fatalf("err = %v", err)
	}
	want(t, got, "+a +test -test +y +t2 -t2 +e +z ~z ~e ~t2 ~y ~test ~a")
}

func TestBranchFailingTest(t *testing.T) {
	b := branch("if", action.Branch{
		Test: action.Chain{step(probe{id: "t", before: fail})},
		Cond: func(*action.Run) bool { t.Error("Cond ran"); return true },
	})
	got, err := run(t, action.Runner{}, action.Chain{step(probe{id: "a"}), b})
	if !errors.Is(err, errBoom) {
		t.Fatalf("err = %v", err)
	}
	want(t, got, "+a +t ~t ~a")
}

func TestBranchOutsideRunner(t *testing.T) {
	err := (&action.Branch{}).Call(t.Context(), &action.Run{}, nil)
	if err == nil {
		t.Fatal("no error")
	}
}

func TestHookPlacement(t *testing.T) {
	var h action.Hooks
	h.Before("b", steps("b1")...)
	h.Before("b", steps("b2")...)
	h.After("b", steps("a1", "a2")...)
	h.Prepend("up", steps("first")...)
	h.Append("up", steps("last")...)
	h.Prepend("halt", steps("other")...)
	h.Before("b1", steps("onhook")...)

	got, err := run(t, action.Runner{Hooks: &h}, steps("a", "b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	want(t, got, "+first +a +b1 +b2 +b +a1 +a2 +c +last -last -c -a2 -a1 -b -b2 -b1 -a -first")
}

func TestHooksReachBranches(t *testing.T) {
	var h action.Hooks
	h.Before("t", steps("bt")...)
	h.After("y", steps("ay")...)
	h.Before("n", steps("bn")...)

	inner := branch("inner", action.Branch{Test: steps("t"), Cond: func(*action.Run) bool { return true }, Then: steps("y"), Else: steps("n")})
	outer := branch("outer", action.Branch{Cond: func(*action.Run) bool { return false }, Else: action.Chain{inner}})
	c := action.Chain{outer}

	rec := &uitest.Recorder{}
	for range 2 {
		r := &action.Run{Action: "up", UI: rec}
		if err := (action.Runner{Hooks: &h}).Run(t.Context(), r, c); err != nil {
			t.Fatal(err)
		}
		want(t, trace(r), "+bt +t -t -bt +y +ay -ay -y")
	}
	// "n" is in a branch that was not taken, which is not the same as absent.
	if got := rec.Text(); got != "" {
		t.Errorf("unexpected messages: %q", got)
	}

	// The shared chain has no trace of the hooks.
	got, err := run(t, action.Runner{}, c)
	if err != nil {
		t.Fatal(err)
	}
	want(t, got, "+t -t +y -y")
}

func TestMissingHookTargetIsReported(t *testing.T) {
	var h action.Hooks
	h.After("zz", steps("x")...)
	h.Before("nope", steps("x")...)
	h.After("nope", steps("x")...)
	h.Before("a", steps("x")...)

	c := steps("a")
	out, missing := h.Apply("up", c)
	if !slices.Equal(missing, []string{"nope", "zz"}) {
		t.Errorf("missing = %q", missing)
	}
	if len(c) != 1 || len(out) != 2 {
		t.Errorf("chain lengths %d, %d", len(c), len(out))
	}

	rec := &uitest.Recorder{}
	if err := (action.Runner{Hooks: &h}).Run(t.Context(), &action.Run{Action: "up", UI: rec}, c); err != nil {
		t.Fatal(err)
	}
	warnings := rec.Text("warn")
	if !strings.Contains(warnings, `"nope"`) || !strings.Contains(warnings, `"zz"`) || strings.Contains(warnings, `"a"`) {
		t.Errorf("warnings = %q", warnings)
	}
}

func TestApplyDoesNotShareStorage(t *testing.T) {
	base := make(action.Chain, 1, 8)
	base[0] = steps("a")[0]
	var h action.Hooks
	h.Append("up", steps("x")...)
	h.Append("halt", steps("y")...)
	up, _ := h.Apply("up", base)
	halt, _ := h.Apply("halt", base)
	up[0].ID = "changed"
	if base[0].ID != "a" || halt[0].ID != "a" || up[1].ID != "x" || halt[1].ID != "y" {
		t.Errorf("shared storage: base %s, up %s, halt %s", base[0].ID, up[1].ID, halt[1].ID)
	}
}

func TestConcurrentRunsOfOneChain(t *testing.T) {
	var h action.Hooks
	h.Before("y", steps("by")...)
	h.Append("up", steps("last")...)
	b := branch("if", action.Branch{Test: action.Chain{result(true)}, Cond: cond, Then: steps("y")})
	c := action.Chain{step(probe{id: "a"}), b, step(probe{id: "z"})}
	rn := action.Runner{Hooks: &h}

	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			r := &action.Run{Action: "up"}
			if err := rn.Run(t.Context(), r, c); err != nil {
				t.Error(err)
			}
			want(t, trace(r), "+a +test -test +by +y +z +last -last -z -y -by -a")
		})
	}
	wg.Wait()
}

func TestKeys(t *testing.T) {
	r := &action.Run{}
	a, b := action.NewKey[int](), action.NewKey[int]()
	if _, ok := a.Get(r); ok {
		t.Error("value in an empty Run")
	}
	var wg sync.WaitGroup
	wg.Go(func() { a.Set(r, 1) })
	wg.Go(func() { b.Set(r, 2) })
	wg.Go(func() { a.Get(r) })
	wg.Wait()
	av, aok := a.Get(r)
	bv, bok := b.Get(r)
	if av != 1 || bv != 2 || !aok || !bok {
		t.Errorf("a = %d %v, b = %d %v", av, aok, bv, bok)
	}

	e := action.NewKey[error]()
	e.Set(r, nil)
	if v, ok := e.Get(r); !ok || v != nil {
		t.Errorf("nil interface: %v %v", v, ok)
	}
}

func TestRunLogsSteps(t *testing.T) {
	var log bytes.Buffer
	runner := action.Runner{Logger: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	chain := action.Chain{step(probe{id: "a"}), step(probe{id: "b", before: func(context.Context, *action.Run) error {
		return errors.New("no disk")
	}})}
	if err := runner.Run(t.Context(), &action.Run{Action: "up"}, chain); err == nil {
		t.Fatal("the run worked")
	}
	at := 0
	for _, want := range []string{
		`msg="step starts" action=up step=a`, `msg="step starts" action=up step=b`,
		`msg="step failed" action=up step=b took=`, `error="no disk"`, `msg="step failed" action=up step=a`,
		`msg="cleanup starts" action=up step=b`, `msg="cleanup starts" action=up step=a`,
	} {
		i := strings.Index(log.String()[at:], want)
		if i < 0 {
			t.Fatalf("no %s in order:\n%s", want, log.String())
		}
		at += i
	}
}

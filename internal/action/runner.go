// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package action

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"time"

	"github.com/NoobforAl/vgo/internal/apperr"
)

// ErrInterrupted is returned by a run that was interrupted. A step that stops
// early because of Interrupted should return it.
var ErrInterrupted = apperr.New(apperr.CodeInterrupted,
	"vgo exited after cleanup due to external interrupt.").
	WithClass("Vagrant::Errors::VagrantInterrupt")

// PanicError is a panic in a step, turned into an error.
type PanicError struct {
	Step  string // the ID of the step
	Value any    // what was passed to panic
	Stack []byte // the stack of the panicking goroutine
}

// Error describes the panic without the stack.
func (e *PanicError) Error() string {
	return fmt.Sprintf("action step %q panicked: %v", e.Step, e.Value)
}

// Unwrap returns the panic value if it is an error.
func (e *PanicError) Unwrap() error {
	err, _ := e.Value.(error)
	return err
}

// Runner runs chains. The zero value is ready to use.
//
// There are two ways to interrupt a run. Closing Interrupt lets the running
// step finish and stops at the next step boundary. Cancelling the context
// passed to Run also aborts the running step. Both are followed by recovery.
type Runner struct {
	// Interrupt is closed to ask the run to stop. When it is nil, a run started
	// from a step uses the channel of the run around it.
	Interrupt <-chan struct{}
	// Hooks, when set, is applied to the chain under the action name of the Run.
	// A hook on a step the chain does not have is reported as a warning.
	Hooks *Hooks
	// Logger records the stacks of panics in Recover and, at the debug level,
	// when each step starts and ends. Nil discards them.
	Logger *slog.Logger
}

// Run runs c. On failure it recovers the entered steps and returns the cause of
// the failure; a panic in a step is returned as a *PanicError.
func (rn Runner) Run(ctx context.Context, r *Run, c Chain) error {
	if rn.Logger == nil {
		rn.Logger = slog.New(slog.DiscardHandler)
	}
	x := &execution{interrupt: rn.Interrupt, log: rn.Logger.With("action", string(r.Action))}
	if x.interrupt == nil {
		x.interrupt = Interrupted(ctx)
	}

	if rn.Hooks != nil {
		var missing []string
		c, missing = rn.Hooks.Apply(r.Action, c)
		if r.UI != nil {
			for _, id := range missing {
				r.UI.Warn(fmt.Sprintf("A hook targets the step %q, which is not part of the action %q.", id, r.Action))
			}
		}
	}

	ctx = context.WithValue(ctx, executionKey{}, x)
	err := x.link(r, c, nil)(ctx)
	if err == nil {
		return nil
	}
	// An aborted step fails in its own way, such as a killed program.
	if ctx.Err() != nil && !errors.Is(err, ErrInterrupted) {
		err = ErrInterrupted.Wrap(err)
	}
	rn.recover(ctx, r, x.entered, err)
	return err
}

// Interrupted returns the channel that is closed when the run behind ctx is
// asked to stop, so that a long wait in a step can end early. It returns nil,
// which blocks forever, outside a run and inside Recover.
func Interrupted(ctx context.Context) <-chan struct{} {
	if x := executionFrom(ctx); x != nil {
		return x.interrupt
	}
	return nil
}

func (rn Runner) recover(ctx context.Context, r *Run, entered []enteredStep, cause error) {
	// Recovery must not be cut short by what stopped the run.
	ctx = context.WithValue(context.WithoutCancel(ctx), executionKey{}, (*execution)(nil))
	for _, e := range slices.Backward(entered) {
		if rec, ok := e.middleware.(Recoverer); ok {
			rn.Logger.DebugContext(ctx, "cleanup starts", "action", string(r.Action), "step", e.id)
			rn.recoverStep(ctx, r, e.id, rec, cause)
		}
	}
}

// recoverStep keeps a panic in one Recover from stopping the others.
func (rn Runner) recoverStep(ctx context.Context, r *Run, id string, rec Recoverer, cause error) {
	defer func() {
		v := recover()
		if v == nil {
			return
		}
		rn.Logger.ErrorContext(ctx, "panic in recover", "step", id, "panic", v, "stack", string(debug.Stack()))
		if r.UI != nil {
			r.UI.Error(fmt.Sprintf("Cleanup of the step %q panicked: %v", id, v))
		}
	}()
	rec.Recover(ctx, r, cause)
}

// executionKey finds the execution of the current run in a context.
type executionKey struct{}

// execution is the progress of one call to Runner.Run.
type execution struct {
	interrupt <-chan struct{}
	log       *slog.Logger
	entered   []enteredStep // oldest first
}

type enteredStep struct {
	id         string
	middleware Middleware
}

func executionFrom(ctx context.Context) *execution {
	x, _ := ctx.Value(executionKey{}).(*execution)
	return x
}

// link returns a Next that runs c and then rest, which may be nil. Every call
// and return of a step is a boundary where an interrupt takes effect.
func (x *execution) link(r *Run, c Chain, rest Next) Next {
	return func(ctx context.Context) error {
		if err := x.stopped(ctx); err != nil {
			return err
		}
		if len(c) == 0 {
			if rest == nil {
				return nil
			}
			return rest(ctx)
		}
		if err := x.enter(ctx, r, c[0], x.link(r, c[1:], rest)); err != nil {
			return err
		}
		return x.stopped(ctx)
	}
}

func (x *execution) stopped(ctx context.Context) error {
	select {
	case <-x.interrupt:
		return ErrInterrupted
	default:
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("action stopped: %w", err)
	}
	return nil
}

// enter runs a step. The time in the log includes the steps after it, which run
// inside it.
func (x *execution) enter(ctx context.Context, r *Run, s Step, next Next) (err error) {
	log, begin := x.log.With("step", s.ID), time.Now()
	log.DebugContext(ctx, "step starts")
	defer func() {
		if v := recover(); v != nil {
			err = &PanicError{Step: s.ID, Value: v, Stack: debug.Stack()}
		}
		took := time.Since(begin).Round(time.Millisecond)
		if err != nil {
			log.DebugContext(ctx, "step failed", "took", took, "error", err)
			return
		}
		log.DebugContext(ctx, "step ends", "took", took)
	}()
	m := s.New()
	x.entered = append(x.entered, enteredStep{id: s.ID, middleware: m})
	return m.Call(ctx, r, next)
}

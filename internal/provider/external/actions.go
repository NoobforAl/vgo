// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package external

import (
	"context"
	"errors"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui"
)

// session is what the steps of one action share.
type session struct {
	m *core.Machine

	task    ui.Task // the progress of "up"
	inPhase bool

	box *box.Box // the box of a machine that "up" creates
	// made is the ID of the machine "up" creates, once the plugin gave it.
	made    made
	started bool // the machine has been started

	// comm and guest are how the steps after the boot work in the machine.
	// ready says that it answered, and guestErr why guest is nil.
	comm     core.Communicator
	guest    core.Guest
	guestErr error
	ready    bool
}

var sessionKey = action.NewKey[*session]()

var errNoSession = errors.New("external: the step ran outside its action")

// phase names what "up" does now and counts what it did before.
func (s *session) phase(name string) {
	s.done()
	s.inPhase = true
	s.task.Describe(name)
}

func (s *session) done() {
	if s.inPhase {
		s.task.Add(1)
		s.inPhase = false
	}
}

// open starts a session for the machine of the run.
func open(r *action.Run) (*session, error) {
	m, ok := core.MachineKey.Get(r)
	if !ok {
		return nil, errors.New("external: the run names no machine")
	}
	s := &session{m: m, task: ui.Discard.Start("", 0, ui.Steps)}
	sessionKey.Set(r, s)
	return s, nil
}

// middleware is a step written as a function.
type middleware func(ctx context.Context, r *action.Run, next action.Next) error

// Call implements action.Middleware.
func (f middleware) Call(ctx context.Context, r *action.Run, next action.Next) error {
	return f(ctx, r, next)
}

// stepID names a step for hooks and triggers.
func stepID(name string) string { return "plugin_provider." + name }

// head is a step that may start the chain or end it.
func head(name string, f middleware) action.Step {
	return action.Step{ID: stepID(name), New: func() action.Middleware { return f }}
}

// around is a step that decides itself what happens before and after the rest.
func around(name string, f func(ctx context.Context, r *action.Run, s *session, next action.Next) error) action.Step {
	return head(name, func(ctx context.Context, r *action.Run, next action.Next) error {
		s, ok := sessionKey.Get(r)
		if !ok {
			return errNoSession
		}
		return f(ctx, r, s, next)
	})
}

// step is a step that does its work, then runs the rest.
func step(name string, work func(ctx context.Context, r *action.Run, s *session) error) action.Step {
	return around(name, func(ctx context.Context, r *action.Run, s *session, next action.Next) error {
		if err := work(ctx, r, s); err != nil {
			return err
		}
		return next(ctx)
	})
}

// inGuest is a step that waits or works in the machine. An interrupt ends it.
func inGuest(name string, work func(ctx context.Context, r *action.Run, s *session) error) action.Step {
	return step(name, func(ctx context.Context, r *action.Run, s *session) error {
		if interrupted(ctx) {
			return action.ErrInterrupted
		}
		wait, cancel := interruptible(ctx)
		defer cancel()
		return orInterrupted(ctx, work(wait, r, s))
	})
}

func branchOn(name string, cond func(*action.Run) bool, then, otherwise action.Chain) action.Step {
	return action.Step{ID: stepID(name), New: func() action.Middleware {
		return &action.Branch{Cond: cond, Then: then, Else: otherwise}
	}}
}

// interruptible returns a context that is also cancelled by the first request
// to interrupt the run, for work that waits.
func interruptible(ctx context.Context) (context.Context, context.CancelFunc) {
	stop := action.Interrupted(ctx)
	out, cancel := context.WithCancel(ctx)
	if stop != nil {
		go func() {
			select {
			case <-stop:
				cancel()
			case <-out.Done():
			}
		}()
	}
	return out, cancel
}

// interrupted reports whether the run was asked to stop.
func interrupted(ctx context.Context) bool {
	select {
	case <-action.Interrupted(ctx):
		return true
	default:
		return ctx.Err() != nil
	}
}

// orInterrupted reports err as an interrupt when that is why it happened.
func orInterrupted(ctx context.Context, err error) error {
	if err != nil && interrupted(ctx) {
		return action.ErrInterrupted.Wrap(err)
	}
	return err
}

// keepOnError reports whether a failed "up" keeps the machine it made.
func keepOnError(r *action.Run) bool {
	keep, _ := core.KeepOnErrorKey.Get(r)
	return keep
}

// abandoned reports an interrupt or a failure nobody expected, such as a panic.
func abandoned(err error) bool {
	if errors.Is(err, action.ErrInterrupted) {
		return true
	}
	_, panicked := errors.AsType[*action.PanicError](err)
	return panicked
}

// reported tells a failure vgo knows and explains from an interrupt and from
// one nobody expected.
func reported(err error) bool {
	if abandoned(err) {
		return false
	}
	_, ok := errors.AsType[*apperr.Error](err)
	return ok
}

// request is what the user asked about provisioning.
func request(r *action.Run) core.ProvisionRequest {
	req, _ := core.ProvisionKey.Get(r)
	return req
}

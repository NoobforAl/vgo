// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package docker

import (
	"context"
	"errors"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui"
)

// session is what the steps of one action share.
type session struct {
	m    *core.Machine
	api  client.APIClient
	spec *spec

	task    ui.Task // the progress of "up"
	inPhase bool

	info       *container.InspectResponse // the container, nil when there is none
	wasRunning bool                       // it ran before this action
	reload     bool
	recreate   bool   // the container is made anew
	image      string // what a new container is made of
	oldImage   string // the image vgo built earlier

	made      []string // networks this run made
	creating  string   // the name of the container being made
	createdID string   // the container this run made
	started   bool
	ready     bool // SSH answered

	unlockPorts func()

	comm     core.Communicator
	guest    core.Guest
	guestErr error
}

var sessionKey = action.NewKey[*session]()

var errNoSession = errors.New("docker: the step ran outside its action")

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

// open starts a session: the machine of the run and the engine.
func (p *provider) open(ctx context.Context, r *action.Run) (*session, error) {
	m, ok := core.MachineKey.Get(r)
	if !ok {
		return nil, errors.New("docker: the run names no machine")
	}
	api, err := p.client(ctx)
	if err != nil {
		return nil, err
	}
	s := &session{m: m, api: api, task: ui.Discard.Start("", 0, ui.Steps)}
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
func stepID(name string) string { return Name + "." + name }

// first is the step that opens the session.
func first(name string, f func(ctx context.Context, r *action.Run, next action.Next) error) action.Step {
	return action.Step{ID: stepID(name), New: func() action.Middleware { return middleware(f) }}
}

// around is a step that decides itself what happens before and after the rest.
func around(name string, f func(ctx context.Context, r *action.Run, s *session, next action.Next) error) action.Step {
	return first(name, func(ctx context.Context, r *action.Run, next action.Next) error {
		s, ok := sessionKey.Get(r)
		if !ok {
			return errNoSession
		}
		return f(ctx, r, s, next)
	})
}

// step is a step that does its work, then runs the rest. An interrupt ends the
// work.
func step(name string, work func(ctx context.Context, r *action.Run, s *session) error) action.Step {
	return around(name, func(ctx context.Context, r *action.Run, s *session, next action.Next) error {
		wait, cancel := interruptible(ctx)
		err := work(wait, r, s)
		cancel()
		if err != nil {
			return orInterrupted(ctx, err)
		}
		return next(ctx)
	})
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
	if err != nil && interrupted(ctx) && !errors.Is(err, action.ErrInterrupted) {
		return action.ErrInterrupted.Wrap(err)
	}
	return err
}

// keepOnError reports whether a failed "up" keeps the container it made.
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

// Package trigger runs the triggers of a machine before and after its actions:
// their messages, abort, commands of this computer and scripts in the machine.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package trigger

import (
	"context"
	"fmt"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/ui"
)

// Errors of triggers.
var (
	// ErrAbort ends vgo because a trigger says so. Its Exit is the status.
	ErrAbort   = apperr.New("triggers_abort", "A trigger is configured to abort. Terminating now...")
	ErrRun     = apperr.New("triggers_run_fail", "The command of a trigger could not be run")
	ErrBadExit = apperr.New("triggers_bad_exit_codes",
		"A script exited with an unacceptable exit code %{code}.").
		WithClass("Vagrant::Errors::TriggersBadExitCodes")
	ErrNotRunning = apperr.New("triggers_guest_not_running",
		"Could not run remote script on %{name} because its state is %{state}").
		WithClass("Vagrant::Errors::TriggersGuestNotRunning")
	ErrNoScripts = apperr.New(apperr.CodeUnsupported,
		"The provider of machine '%{name}' cannot run the run_remote of a trigger.")
)

// Stage says whether triggers run before or after an action.
type Stage string

// The stages.
const (
	Before Stage = "before"
	After  Stage = "after"
)

// running is the state ID that providers give a machine that is up.
const running = "running"

// Executor runs triggers. The zero value needs a Platform.
type Executor struct {
	// Runner runs the commands of this computer. Nil runs real programs.
	Runner   process.Runner
	Platform platform.Platform
	// Interrupt is closed to stop, which also ends a command that is running.
	// Cancelling the context of Fire does the same.
	Interrupt <-chan struct{}
}

// Machine is the machine whose action the triggers run around.
type Machine struct {
	Name string
	// Root is the project directory, from which a relative run.path starts.
	Root string
	UI   ui.UI
	// State returns the state ID of the machine. Only run_remote asks.
	State func(context.Context) (string, error)
	// Script runs a shell provisioner in the running machine. Nil if the
	// provider cannot.
	Script func(context.Context, *config.Provisioner) error
}

// Fire runs the triggers of the stage that are for the action on the machine, in
// order. It returns an error for a failure that on_error does not pass over, for
// an abort and for an interrupt.
func (x Executor) Fire(ctx context.Context, stage Stage, name action.Name, triggers config.Triggers, m Machine) error {
	list := triggers.Before
	if stage == After {
		list = triggers.After
	}
	var selected []*config.Trigger
	for _, t := range list {
		if t.AppliesTo(string(name), m.Name) {
			selected = append(selected, t)
		}
	}
	if len(selected) == 0 {
		return nil
	}

	// The first interrupt may only close the channel, and a command that is
	// running has to end then too.
	stoppable, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-x.Interrupt:
			cancel()
		case <-stoppable.Done():
		}
	}()

	m.UI.Info(fmt.Sprintf("Running action triggers %s %s ...", stage, name))
	for _, t := range selected {
		if err := x.interrupted(ctx); err != nil {
			return err
		}
		err := x.fire(stoppable, t, m)
		// An interrupt is not a failure that on_error may pass over.
		if stop := x.interrupted(ctx); stop != nil {
			if err != nil {
				return action.ErrInterrupted.Wrap(err)
			}
			return stop
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (x Executor) interrupted(ctx context.Context) error {
	select {
	case <-x.Interrupt:
		return action.ErrInterrupted
	default:
	}
	if err := ctx.Err(); err != nil {
		return action.ErrInterrupted.Wrap(err)
	}
	return nil
}

// fire runs one trigger, in Vagrant's order.
func (x Executor) fire(ctx context.Context, t *config.Trigger, m Machine) error {
	if t.Name != "" {
		m.UI.Info("Running trigger: " + t.Name + "...")
	} else {
		m.UI.Info("Running trigger...")
	}
	if t.Info != "" {
		m.UI.Info(t.Info)
	}
	if t.Warn != "" {
		m.UI.Warn(t.Warn)
	}
	if t.Abort != 0 {
		abort := ErrAbort.With("status", t.Abort)
		abort.Exit = t.Abort
		return abort
	}
	if t.Run != nil {
		if err := x.failed(ctx, t, m, x.run(ctx, t, m)); err != nil {
			return err
		}
	}
	if t.RunRemote != nil {
		return x.failed(ctx, t, m, x.runRemote(ctx, t, m))
	}
	return nil
}

// failed applies on_error to the failure of a command or script.
func (x Executor) failed(ctx context.Context, t *config.Trigger, m Machine, err error) error {
	// The context ends only for an interrupt while the trigger runs.
	if err == nil || ctx.Err() != nil || x.interrupted(ctx) != nil {
		return err
	}
	m.UI.Error("Trigger run failed")
	if !t.ContinueOnError {
		return err
	}
	m.UI.Error(err.Error())
	m.UI.Warn("Trigger configured to continue on error...")
	return nil
}

func (x Executor) runRemote(ctx context.Context, t *config.Trigger, m Machine) error {
	state, err := m.State(ctx)
	if err != nil {
		return fmt.Errorf("find the state of machine %q: %w", m.Name, err)
	}
	if state != running {
		return ErrNotRunning.With("name", m.Name).With("state", state)
	}
	if m.Script == nil {
		return ErrNoScripts.With("name", m.Name)
	}
	return m.Script(ctx, t.RunRemote)
}

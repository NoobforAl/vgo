// Package destroy implements "vgo destroy".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package destroy

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo destroy [options] [name|id]"

const parallelWarning = "Destroying guests with `--parallel` automatically enables `--force`.\n" +
	"Press ctrl-c to cancel."

var errRequiresForce = apperr.New("destroy_requires_force",
	"Destroy doesn't have a TTY to ask for confirmation. Please pass the\n"+
		"`--force` flag to force a destroy, otherwise attach a TTY so that\n"+
		"the destroy can be confirmed.").
	WithClass("Vagrant::Errors::DestroyRequiresForce")

// parallelGrace is how long "--parallel" without "--force" can be cancelled.
var parallelGrace = 5 * time.Second

// maxAsks bounds how often a confirmation is repeated: the end of the input
// reads as an empty answer for ever.
const maxAsks = 10

// Command returns "vgo destroy".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:        "destroy",
		Synopsis:    "stops and deletes all traces of the vagrant machine",
		Primary:     true,
		StopsSafely: true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

// options is what the command line asked for.
type options struct{ force, graceful, parallel bool }

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("destroy", pflag.ContinueOnError)
	force := fs.BoolP("force", "f", false, "Destroy without confirmation")
	parallel := project.Negatable(fs, "parallel", false,
		"Run in parallel if the provider supports it (enables --force)")
	graceful := fs.BoolP("graceful", "g", false, "Gracefully poweroff of VM")
	names, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	p, err := project.Open(inv, registry)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	o := options{force: *force, graceful: *graceful, parallel: parallel.Value}
	if o.parallel && !o.force {
		inv.UI.Warn(parallelWarning)
		if err := pause(ctx, inv.Interrupt); err != nil {
			return 1, err
		}
		o.force = true
	}
	return destroy(ctx, inv, p, names, o)
}

func pause(ctx context.Context, interrupt <-chan struct{}) error {
	timer := time.NewTimer(parallelGrace)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-interrupt:
		return action.ErrInterrupted
	case <-ctx.Done():
		return action.ErrInterrupted.Wrap(ctx.Err())
	}
}

// destroy removes the machines and gives Vagrant's exit status: 0 when every
// machine that existed is gone or changed, 1 when none of them is, 2 otherwise.
func destroy(ctx context.Context, inv *cli.Invocation, p *project.Project, names []string, o options) (int, error) {
	machines, err := p.Targets(ctx, names, core.TargetOptions{Reverse: true})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	before := make(map[*core.Machine]core.StateID, len(machines))
	for _, m := range machines {
		st, stateErr := m.State(ctx)
		if stateErr != nil {
			return 1, stateErr //nolint:wrapcheck // already names the machine
		}
		before[m] = st.ID
	}
	err = p.RunBatch(ctx, machines, o.parallel, func(ctx context.Context, m *core.Machine) error {
		return one(ctx, inv, m, before[m], o)
	})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}

	declined := 0
	for _, m := range machines {
		if before[m] == core.StateNotCreated {
			continue
		}
		st, err := m.State(ctx)
		if err != nil {
			return 1, err //nolint:wrapcheck // already names the machine
		}
		if st.ID == before[m] {
			declined++
		}
	}
	switch declined {
	case 0:
		return 0, nil
	case len(machines):
		return 1, nil
	default:
		return 2, nil
	}
}

func one(ctx context.Context, inv *cli.Invocation, m *core.Machine, state core.StateID, o options) error {
	if state == core.StateNotCreated {
		// A machine removed behind vgo's back still has an ID. Its action runs,
		// which clears what is left and says that there is no machine.
		if m.ID() == "" {
			m.UI().Info(project.NotCreatedMessage)
			return nil
		}
	} else if !o.force {
		confirmed, err := confirm(ctx, inv, m)
		if err != nil {
			return err
		}
		if !confirmed {
			m.UI().Info(fmt.Sprintf("The VM '%s' will not be destroyed, since the confirmation\nwas declined.", m.Name()))
			return nil
		}
	}
	return m.Action(ctx, "destroy", func(r *action.Run) { //nolint:wrapcheck // already a message for the user
		core.ForceHaltKey.Set(r, !o.graceful)
	})
}

// confirm asks until the answer is "y" or "n", as Vagrant does.
func confirm(ctx context.Context, inv *cli.Invocation, m *core.Machine) (bool, error) {
	ui := m.UI()
	if !ui.Interactive() {
		return false, errRequiresForce
	}
	question := fmt.Sprintf("Are you sure you want to destroy the '%s' VM? [y/N] ", m.Name())
	for range maxAsks {
		answer, err := project.Ask(ctx, inv.Interrupt, ui, question)
		if err != nil {
			return false, err //nolint:wrapcheck // already a message for the user
		}
		if strings.EqualFold(answer, "y") {
			return true, nil
		}
		if strings.EqualFold(answer, "n") {
			break
		}
	}
	return false, nil
}

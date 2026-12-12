// Package halt implements "vgo halt".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package halt

import (
	"context"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo halt [options] [name|id]"

// Command returns "vgo halt".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:        "halt",
		Synopsis:    "stops the vagrant machine",
		Primary:     true,
		StopsSafely: true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("halt", pflag.ContinueOnError)
	force := fs.BoolP("force", "f", false, "Force shut down (equivalent of pulling power)")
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
	machines, err := p.Targets(ctx, names, core.TargetOptions{Reverse: true})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	err = p.RunBatch(ctx, machines, false, func(ctx context.Context, m *core.Machine) error {
		return stop(ctx, m, *force)
	})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	return 0, nil
}

func stop(ctx context.Context, m *core.Machine, force bool) error {
	st, err := m.State(ctx)
	if err != nil {
		return err //nolint:wrapcheck // already names the machine
	}
	// A machine that was removed behind vgo's back still has an ID. Its action
	// runs, which clears what is left and says that there is no machine.
	if st.ID == core.StateNotCreated && m.ID() == "" {
		m.UI().Info(project.NotCreatedMessage)
		return nil
	}
	return m.Action(ctx, "halt", func(r *action.Run) { //nolint:wrapcheck // already a message for the user
		core.ForceHaltKey.Set(r, force)
	})
}

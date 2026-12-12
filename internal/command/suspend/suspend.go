// Package suspend implements "vgo suspend".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package suspend

import (
	"context"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/state"
)

const usage = "Usage: vgo suspend [options] [name|id]"

const nothingIndexed = "No machines to suspend: the global index is empty."

var errAllArguments = apperr.New("command_suspend_all_arguments",
	"The suspend command with the `--all-global` flag does not take any arguments.").
	WithClass("Vagrant::Errors::CommandSuspendAllArgs")

// Command returns "vgo suspend".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:        "suspend",
		Synopsis:    "suspends the machine",
		Primary:     true,
		StopsSafely: true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("suspend", pflag.ContinueOnError)
	all := fs.BoolP("all-global", "a", false, "Suspend all running vms globally.")
	names, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	if *all {
		if len(names) > 0 {
			return 1, errAllArguments
		}
		if names, err = indexed(inv); err != nil {
			return 1, err
		}
		// Without names the machines of this directory would be meant.
		if len(names) == 0 {
			inv.UI.Info(nothingIndexed)
			return 0, nil
		}
	}
	sel, err := project.Select(ctx, inv, registry, names, core.TargetOptions{})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	err = sel.RunBatch(ctx, false, func(ctx context.Context, m *core.Machine) error {
		none, checkErr := project.NotCreated(ctx, m)
		if checkErr != nil || none {
			return checkErr //nolint:wrapcheck // already names the machine
		}
		return m.Action(ctx, "suspend") //nolint:wrapcheck // already a message for the user
	})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	return 0, nil
}

// indexed returns the IDs of every machine of the global index.
func indexed(inv *cli.Invocation) ([]string, error) {
	home, err := state.NewHome(inv.Platform)
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the directory
	}
	entries, err := home.Index().List()
	if err != nil {
		return nil, err //nolint:wrapcheck // already a message for the user
	}
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.ID)
	}
	return ids, nil
}

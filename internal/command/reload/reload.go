// Package reload implements "vgo reload".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package reload

import (
	"context"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo reload [vm-name]"

// Command returns "vgo reload".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:        "reload",
		Synopsis:    "restarts vgo machine, loads new Vagrantfile configuration",
		Primary:     true,
		StopsSafely: true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("reload", pflag.ContinueOnError)
	var provision project.ProvisionFlags
	provision.AddSwitch(fs)
	provision.AddWith(fs)
	force := fs.BoolP("force", "f", false, "Force shut down (equivalent of pulling power)")
	names, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	sel, err := project.Select(ctx, inv, registry, names, core.TargetOptions{})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	// Every machine is checked before the first one is stopped.
	if err = sel.Validate(inv.UI); err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if err = project.CheckProvisionWith(sel.Machines, provision.Only(), inv.PluginTypes.Provisioners); err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	var reloaded []*core.Machine
	request := provision.Request()
	err = sel.RunBatch(ctx, false, func(ctx context.Context, m *core.Machine) error {
		none, checkErr := project.NotCreated(ctx, m)
		if checkErr != nil || none {
			return checkErr //nolint:wrapcheck // already names the machine
		}
		actionErr := m.Action(ctx, "reload", func(r *action.Run) {
			core.ForceHaltKey.Set(r, *force)
			core.ProvisionKey.Set(r, request)
		})
		// The action clears the ID of a machine that turned out to be gone.
		if actionErr == nil && m.ID() != "" {
			reloaded = append(reloaded, m)
		}
		return actionErr //nolint:wrapcheck // already a message for the user
	})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	project.PostUpMessages(inv.UI, reloaded)
	return 0, nil
}

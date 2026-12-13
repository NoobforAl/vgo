// Package resume implements "vgo resume".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package resume

import (
	"context"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo resume [vm-name]"

// Command returns "vgo resume".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:        "resume",
		Synopsis:    "resume a suspended vgo machine",
		Primary:     true,
		StopsSafely: true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("resume", pflag.ContinueOnError)
	var provision project.ProvisionFlags
	provision.AddSwitch(fs)
	provision.AddWith(fs)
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
	request := provision.Request()
	// As in Vagrant, a plain resume works whatever has happened to the
	// configuration since. Provisioning that was asked for needs a sound one.
	if request.Mode == core.ProvisionForced {
		if err = sel.Validate(inv.UI); err != nil {
			return 1, err //nolint:wrapcheck // already a message for the user
		}
	}
	if err = project.CheckProvisionWith(sel.Machines, provision.Only(), inv.PluginTypes.Provisioners); err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	err = sel.RunBatch(ctx, false, func(ctx context.Context, m *core.Machine) error {
		none, checkErr := project.NotCreated(ctx, m)
		if checkErr != nil || none {
			return checkErr //nolint:wrapcheck // already names the machine
		}
		return m.Action(ctx, "resume", func(r *action.Run) { //nolint:wrapcheck // already a message for the user
			core.ProvisionKey.Set(r, request)
		})
	})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	return 0, nil
}

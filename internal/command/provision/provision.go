// Package provision implements "vgo provision".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package provision

import (
	"context"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo provision [vm-name] [--provision-with x,y,z]"

// Command returns "vgo provision".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:        "provision",
		Synopsis:    "provisions the vagrant machine",
		Primary:     true,
		StopsSafely: true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("provision", pflag.ContinueOnError)
	var flags project.ProvisionFlags
	flags.AddWith(fs)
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
	// Every machine is checked before the first one is touched.
	if err = sel.Validate(inv.UI); err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if err = project.CheckProvisionWith(sel.Machines, flags.Only(), inv.PluginTypes.Provisioners); err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	// Asked for by name, provisioners run again.
	request := core.ProvisionRequest{Mode: core.ProvisionForced, Only: flags.Only()}
	err = sel.RunBatch(ctx, false, func(ctx context.Context, m *core.Machine) error {
		return m.Action(ctx, "provision", func(r *action.Run) { //nolint:wrapcheck // already a message for the user
			core.ProvisionKey.Set(r, request)
		})
	})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	return 0, nil
}

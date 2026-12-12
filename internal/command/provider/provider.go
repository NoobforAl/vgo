// Package provider implements "vgo provider".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package provider

import (
	"context"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = `Usage: vgo provider [options] [args]

This command interacts with the provider for this environment.
With no arguments, it'll output the default provider for this
environment.`

// Command returns "vgo provider".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:     "provider",
		Synopsis: "show provider for this environment",
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("provider", pflag.ContinueOnError)
	install := fs.Bool("install", false, "Installs the provider if possible (not supported yet)")
	usable := fs.Bool("usable", false, "Checks if the named provider is usable")
	names, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	if *install && !*usable {
		return 1, project.ErrFlagUnsupported.With("flag", "--install").
			With("reason", "install a provider with \"vgo install <name>\"")
	}
	p, err := project.Open(inv, registry)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	machines, err := p.Targets(ctx, names, core.TargetOptions{Single: true})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	// Single gives exactly one machine.
	m := machines[0]
	m.UI().Machine("provider-name", m.ProviderName())
	inv.UI.Output(m.ProviderName())
	if *usable && m.Descriptor().Usable(ctx) != nil {
		return 1, nil
	}
	return 0, nil
}

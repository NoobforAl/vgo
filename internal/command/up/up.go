// Package up implements "vgo up".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package up

import (
	"context"
	"fmt"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo up [options] [name|id]"

const noMachines = "No machines to bring up. This is usually because all machines are\n" +
	"set to `autostart: false`, which means you have to explicitly specify\n" +
	"the name of the machine to bring up."

const postUp = "Machine '%s' has a post `vgo up` message. This is a message\n" +
	"from the creator of the Vagrantfile, and not from vgo itself:\n\n%s"

// options is what the command line asked for.
type options struct {
	provider                               string
	parallel, keepOnError, ignoreDiskSpace bool
	provision                              core.ProvisionRequest
}

// Command returns "vgo up".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:        "up",
		Synopsis:    "starts and provisions the vagrant environment",
		Primary:     true,
		StopsSafely: true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("up", pflag.ContinueOnError)
	var provision project.ProvisionFlags
	provision.AddSwitch(fs)
	provision.AddWith(fs)
	destroyOnError := project.Negatable(fs, "destroy-on-error", true, "Destroy the machine if any fatal error happens")
	parallel := project.Negatable(fs, "parallel", true, "Run in parallel if the provider supports it")
	provider := fs.String("provider", "", "Back the machine with a specific provider")
	installProvider := project.Negatable(fs, "install-provider", false, "Install the provider first (not supported yet)")
	ignoreSpace := fs.Bool("ignore-disk-space", false, "Continue even if the disk looks too small")
	names, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	if installProvider.Given && installProvider.Value {
		return 1, project.ErrFlagUnsupported.With("flag", "--install-provider").
			With("reason", "\"up\" installs no provider, \"vgo install\" does")
	}
	return bringUp(ctx, inv, registry, names, options{
		provider: *provider, parallel: parallel.Value, keepOnError: !destroyOnError.Value,
		provision: provision.Request(), ignoreDiskSpace: *ignoreSpace,
	})
}

func bringUp(ctx context.Context, inv *cli.Invocation, registry core.Registry, names []string, o options) (int, error) {
	p, err := project.Open(inv, registry)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	machines, err := p.Targets(ctx, names, core.TargetOptions{Provider: o.provider, Autostart: true})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if len(machines) == 0 {
		inv.UI.Info(noMachines)
		return 0, nil
	}
	// Every machine is checked before the first one is touched.
	if err = p.Validate(inv.UI, machines); err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if err = project.CheckProvisionWith(machines, o.provision.Only); err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	for _, m := range machines {
		inv.UI.Info("Bringing machine '" + m.Name() + "' up with '" + m.ProviderName() + "' provider...")
	}
	err = p.RunBatch(ctx, machines, o.parallel, func(ctx context.Context, m *core.Machine) error {
		return m.Action(ctx, "up", func(r *action.Run) { //nolint:wrapcheck // already a message for the user
			core.KeepOnErrorKey.Set(r, o.keepOnError)
			core.ProvisionKey.Set(r, o.provision)
			core.IgnoreDiskSpaceKey.Set(r, o.ignoreDiskSpace)
		})
	})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	for _, m := range machines {
		if message := m.Config().VM.PostUpMessage.V; message != "" {
			inv.UI.Info("")
			m.UI().Success(fmt.Sprintf(postUp, m.Name(), message))
		}
	}
	return 0, nil
}

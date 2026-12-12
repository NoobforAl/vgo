// Package status implements "vgo status".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package status

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo status [name|id]"

const listing = "This environment represents multiple VMs. The VMs are all listed\n" +
	"above with their current state. For more information about a specific\n" +
	"VM, run `vgo status NAME`."

// minNameWidth is the width of the name column unless a name is longer.
const minNameWidth = 25

// Command returns "vgo status".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:     "status",
		Synopsis: "outputs status of the vagrant machine",
		Primary:  true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	names, done, err := inv.Parse(pflag.NewFlagSet("status", pflag.ContinueOnError), usage)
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
	machines, err := p.Targets(ctx, names, core.TargetOptions{})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}

	width := minNameWidth
	for _, m := range machines {
		width = max(width, len(m.Name()))
	}
	lines := make([]string, 0, len(machines))
	var long string
	for _, m := range machines {
		st, err := m.State(ctx)
		if err != nil {
			return 1, err //nolint:wrapcheck // already names the machine
		}
		long = st.Long
		lines = append(lines, fmt.Sprintf("%-*s %s (%s)", width, m.Name(), st.Short, m.ProviderName()))
		ui := m.UI()
		ui.Machine("provider-name", m.ProviderName())
		ui.Machine("state", string(st.ID))
		ui.Machine("state-human-short", st.Short)
		ui.Machine("state-human-long", st.Long)
	}
	if len(lines) != 1 {
		long = listing
	}
	inv.UI.Info("Current machine states:\n\n" + strings.Join(lines, "\n") + "\n\n" + long)
	return 0, nil
}

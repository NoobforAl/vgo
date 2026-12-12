// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package snapshot

import (
	"context"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const listUsage = "Usage: vgo snapshot list [options] [vm-name]\n\n" +
	"List all snapshots taken for a machine."

const (
	listNone       = "No snapshots have been taken yet!"
	listNoneDetail = "You can take a snapshot using `vgo snapshot save`. Note that\n" +
		"not all providers support this yet. Once a snapshot is taken, you\n" +
		"can list them using this command, and use commands such as\n" +
		"`vgo snapshot restore` to go back to a certain snapshot."
)

func list(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	names, done, err := inv.Parse(pflag.NewFlagSet("snapshot list", pflag.ContinueOnError), listUsage)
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
	return each(ctx, sel, func(ctx context.Context, m *core.Machine) error {
		if m.ID() == "" {
			m.UI().Info(project.NotCreatedMessage)
			return nil
		}
		taken, err := snapshots(ctx, m)
		if err != nil {
			return err
		}
		if len(taken) == 0 {
			m.UI().Output(listNone)
			m.UI().Detail(listNoneDetail)
			return nil
		}
		m.UI().Output("")
		// The names are without a prefix, so that they can be copied.
		for _, name := range taken {
			inv.UI.Detail(name)
		}
		return nil
	})
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package snapshot

import (
	"context"
	"fmt"
	"slices"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/core"
)

const saveUsage = "Usage: vgo snapshot save [options] [vm-name] <name>\n\n" +
	"Take a snapshot of the current state of the machine. The snapshot\n" +
	"can be restored via `vgo snapshot restore` at any point in the\n" +
	"future to get back to this exact machine state.\n\n" +
	"If no vm-name is given, vgo will take a snapshot of\n" +
	"the entire environment with the same snapshot name.\n\n" +
	"Snapshots are useful for experimenting in a machine and being able\n" +
	"to rollback quickly."

const skipped = "Machine '%s' has not been created yet, and therefore cannot save snapshots. Skipping..."

func save(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("snapshot save", pflag.ContinueOnError)
	force := fs.BoolP("force", "f", false, "Replace snapshot without confirmation")
	sel, name, err := named(ctx, inv, registry, fs, saveUsage)
	switch {
	case err != nil:
		return 1, err
	case sel == nil:
		return 0, nil
	}
	return each(ctx, sel, func(ctx context.Context, m *core.Machine) error {
		if _, ok := m.Provider().(core.Snapshotter); !ok {
			return errNotSupported
		}
		if m.ID() == "" {
			inv.UI.Warn(fmt.Sprintf(skipped, m.Name()))
			return nil
		}
		existing, err := snapshots(ctx, m)
		if err != nil {
			return err
		}
		request := core.SnapshotRequest{Name: name}
		if slices.Contains(existing, name) {
			if !*force {
				return errConflict
			}
			if err := act(ctx, m, "snapshot_delete", request, core.ProvisionRequest{}); err != nil {
				return err
			}
		}
		return act(ctx, m, "snapshot_save", request, core.ProvisionRequest{})
	})
}

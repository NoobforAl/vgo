// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package snapshot

import (
	"context"
	"slices"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const restoreUsage = "Usage: vgo snapshot restore [options] [vm-name] <name>\n\n" +
	"Restore a snapshot taken previously with snapshot save."

const deleteUsage = "Usage: vgo snapshot delete [options] [vm-name] <name>\n\n" +
	"Delete a snapshot taken previously with snapshot save."

const notProvisioned = "Warning: the provisioning options have no effect with --no-start, as the\n" +
	"machine is not started."

// startFlags is how a restored machine is started.
type startFlags struct {
	provision project.ProvisionFlags
	noStart   *bool
}

func (f *startFlags) add(fs *pflag.FlagSet) {
	f.provision.AddSwitch(fs)
	f.provision.AddWith(fs)
	f.noStart = fs.Bool("no-start", false, "Don't start the snapshot after the restore")
}

// check looks at every machine before the first one is stopped.
func (f *startFlags) check(inv *cli.Invocation, sel *project.Selection) error {
	// The configuration is what a machine is started with.
	if !*f.noStart {
		if err := sel.Validate(inv.UI); err != nil {
			return err //nolint:wrapcheck // already a message for the user
		}
	} else if f.provision.Request().Mode == core.ProvisionForced {
		inv.UI.Warn(notProvisioned)
	}
	return project.CheckProvisionWith(sel.Machines, f.provision.Only(), inv.PluginTypes.Provisioners) //nolint:wrapcheck // already a message for the user
}

// require returns errNotFound unless the machine has the snapshot.
func require(ctx context.Context, m *core.Machine, name string) error {
	existing, err := snapshots(ctx, m)
	if err != nil {
		return err
	}
	if !slices.Contains(existing, name) {
		return errNotFound.With("snapshot_name", name).With("machine", m.Name())
	}
	return nil
}

func restore(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("snapshot restore", pflag.ContinueOnError)
	var flags startFlags
	flags.add(fs)
	sel, name, err := named(ctx, inv, registry, fs, restoreUsage)
	switch {
	case err != nil:
		return 1, err
	case sel == nil:
		return 0, nil
	}
	if err = flags.check(inv, sel); err != nil {
		return 1, err
	}
	return each(ctx, sel, func(ctx context.Context, m *core.Machine) error {
		if err := require(ctx, m, name); err != nil {
			return err
		}
		return act(ctx, m, "snapshot_restore",
			core.SnapshotRequest{Name: name, NoStart: *flags.noStart}, flags.provision.Request())
	})
}

func remove(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("snapshot delete", pflag.ContinueOnError)
	sel, name, err := named(ctx, inv, registry, fs, deleteUsage)
	switch {
	case err != nil:
		return 1, err
	case sel == nil:
		return 0, nil
	}
	return each(ctx, sel, func(ctx context.Context, m *core.Machine) error {
		if err := require(ctx, m, name); err != nil {
			return err
		}
		return act(ctx, m, "snapshot_delete", core.SnapshotRequest{Name: name}, core.ProvisionRequest{})
	})
}

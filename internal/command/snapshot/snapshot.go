// Package snapshot implements "vgo snapshot" and its subcommands.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package snapshot

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = `Usage: vgo snapshot <subcommand> [<args>]

Available subcommands:
     delete
     list
     pop
     push
     restore
     save

For help on any individual subcommand run ` + "`vgo snapshot <subcommand> -h`"

// Errors of the snapshot subcommands.
var (
	errNotSupported = apperr.New(apperr.CodeUnsupported,
		"This provider doesn't support snapshots.\n\n"+
			"This may be intentional or this may be a bug. If this provider\n"+
			"should support snapshots, then please report this as a bug to the\n"+
			"maintainer of the provider.").
		WithClass("Vagrant::Errors::SnapshotNotSupported")
	errNotFound = apperr.New("snapshot_not_found",
		"The snapshot name `%{snapshot_name}` was not found for the\n"+
			"virtual machine `%{machine}`.").
		WithClass("Vagrant::Errors::SnapshotNotFound")
	errConflict = apperr.New("snapshot_force",
		"You must include the `--force` option to replace an existing snapshot.").
		WithClass("Vagrant::Errors::SnapshotConflictFailed")
)

// subcommand runs one subcommand, whose arguments are inv.Args.
type subcommand func(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error)

var subcommands = map[string]subcommand{
	"delete":  remove,
	"list":    list,
	"pop":     pop,
	"push":    push,
	"restore": restore,
	"save":    save,
}

// Command returns "vgo snapshot".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:        "snapshot",
		Synopsis:    "manages snapshots",
		Primary:     true,
		StopsSafely: true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	// What stands before the subcommand is for "snapshot" itself.
	at := slices.IndexFunc(inv.Args, func(a string) bool { return !strings.HasPrefix(a, "-") })
	own := inv.Args
	if at >= 0 {
		own = inv.Args[:at]
	}
	if slices.Contains(own, "-h") || slices.Contains(own, "--help") {
		inv.UI.Output(usage)
		return 0, nil
	}
	if len(own) > 0 {
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}
	if at < 0 || subcommands[inv.Args[at]] == nil {
		return 1, project.ErrInvalidUsage.With("help", usage)
	}
	rest := *inv
	rest.Args = inv.Args[at+1:]
	return subcommands[inv.Args[at]](ctx, &rest, registry)
}

// snapshots returns the names of the snapshots of a machine whose provider
// keeps them.
func snapshots(ctx context.Context, m *core.Machine) ([]string, error) {
	keeper, ok := m.Provider().(core.Snapshotter)
	if !ok {
		return nil, errNotSupported
	}
	names, err := keeper.Snapshots(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the snapshots of machine %q: %w", m.Name(), err)
	}
	return names, nil
}

// act runs a snapshot action on the machine.
func act(ctx context.Context, m *core.Machine, name action.Name,
	request core.SnapshotRequest, provision core.ProvisionRequest,
) error {
	return m.Action(ctx, name, func(r *action.Run) { //nolint:wrapcheck // already a message for the user
		core.SnapshotKey.Set(r, request)
		core.ProvisionKey.Set(r, provision)
	})
}

// named parses "[vm-name] <name>" and returns the machines and the name. A nil
// Selection says that there is nothing left to do.
func named(ctx context.Context, inv *cli.Invocation, registry core.Registry,
	fs *pflag.FlagSet, banner string,
) (*project.Selection, string, error) {
	args, done, err := inv.Parse(fs, banner)
	if err != nil || done {
		return nil, "", err //nolint:wrapcheck // already a message for the user
	}
	if len(args) == 0 || len(args) > 2 {
		return nil, "", project.ErrInvalidUsage.With("help", banner)
	}
	name := args[len(args)-1]
	sel, err := project.Select(ctx, inv, registry, args[:len(args)-1], core.TargetOptions{})
	if err != nil {
		return nil, "", err //nolint:wrapcheck // already a message for the user
	}
	return sel, name, nil
}

// each does something to every machine, one after the other.
func each(ctx context.Context, sel *project.Selection,
	do func(ctx context.Context, m *core.Machine) error,
) (int, error) {
	if err := sel.RunBatch(ctx, false, do); err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	return 0, nil
}

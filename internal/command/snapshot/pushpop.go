// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package snapshot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"time"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/state"
)

const pushUsage = "Usage: vgo snapshot push [options] [vm-name]\n\n" +
	"Take a snapshot of the current state of the machine and 'push'\n" +
	"it onto the stack of states. You can use `vgo snapshot pop`\n" +
	"to restore back to this state at any time.\n\n" +
	"If you use `vgo snapshot save` or restore at any point after\n" +
	"a push, pop will still bring you back to this pushed state."

const popUsage = "Usage: vgo snapshot pop [options] [vm-name]\n\n" +
	"Restore state that was pushed onto the snapshot stack\n" +
	"with `vgo snapshot push`."

const (
	nothingToPush = "Not created. Cannot push snapshot state."
	noPushed      = "No pushed snapshot found!\n\n" +
		"Use `vgo snapshot push` to push a snapshot to restore to."
)

// pushed matches the names "push" gives, which start with the time.
var pushed = regexp.MustCompile(`^push_\d+_\d+$`)

// stack runs do on every machine that exists, one run of vgo at a time: two
// pops must not restore the same snapshot.
func stack(ctx context.Context, inv *cli.Invocation, sel *project.Selection,
	do func(ctx context.Context, m *core.Machine) error,
) (int, error) {
	home, err := state.NewHome(inv.Platform)
	if err != nil {
		return 1, err //nolint:wrapcheck // already names the directory
	}
	return each(ctx, sel, func(ctx context.Context, m *core.Machine) (err error) {
		if m.ID() == "" {
			m.UI().Info(nothingToPush)
			return nil
		}
		sum := sha256.Sum256([]byte(m.Data().Dir()))
		lock, err := home.Lock(ctx, "snapshot-stack-"+hex.EncodeToString(sum[:16]))
		if err != nil {
			return fmt.Errorf("lock the snapshot stack of machine %q: %w", m.Name(), err)
		}
		defer func() { err = errors.Join(err, lock.Unlock()) }()
		return do(ctx, m)
	})
}

func push(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	names, done, err := inv.Parse(pflag.NewFlagSet("snapshot push", pflag.ContinueOnError), pushUsage)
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
	return stack(ctx, inv, sel, func(ctx context.Context, m *core.Machine) error {
		if _, ok := m.Provider().(core.Snapshotter); !ok {
			return errNotSupported
		}
		// The number only keeps two pushes of one second apart.
		name := fmt.Sprintf("push_%d_%d", time.Now().Unix(), rand.IntN(10000)) // #nosec G404 -- not a secret
		return act(ctx, m, "snapshot_save", core.SnapshotRequest{Name: name}, core.ProvisionRequest{})
	})
}

func pop(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("snapshot pop", pflag.ContinueOnError)
	var flags startFlags
	flags.add(fs)
	noDelete := fs.Bool("no-delete", false, "Don't delete the snapshot after the restore")
	names, done, err := inv.Parse(fs, popUsage)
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
	if err = flags.check(inv, sel); err != nil {
		return 1, err
	}
	return stack(ctx, inv, sel, func(ctx context.Context, m *core.Machine) error {
		taken, err := snapshots(ctx, m)
		if err != nil {
			return err
		}
		// As in Vagrant, the newest push is the last name in order.
		slices.Sort(taken)
		slices.Reverse(taken)
		at := slices.IndexFunc(taken, pushed.MatchString)
		if at < 0 {
			m.UI().Info(noPushed)
			return nil
		}
		return act(ctx, m, "snapshot_restore",
			core.SnapshotRequest{Name: taken[at], NoStart: *flags.noStart, Delete: !*noDelete},
			flags.provision.Request())
	})
}

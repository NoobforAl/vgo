// Package rsync implements "vgo rsync".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package rsync

import (
	"context"
	"fmt"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/syncedfolder"
)

const usage = "Usage: vgo rsync [vm-name]\n\n" +
	"This command forces any synced folders with type 'rsync' to sync.\n" +
	"RSync is not an automatic sync so a manual command is used."

const notReady = "The machine is reporting that it is not ready for rsync to\n" +
	"communicate with it. Verify that this machine is properly running."

// Command returns "vgo rsync". connect and detect are how the machine is
// reached.
func Command(registry core.Registry, connect project.Connector, detect project.GuestDetector) cli.Command {
	return cli.Command{
		Name:        "rsync",
		Synopsis:    "syncs rsync synced folders to remote machine",
		StopsSafely: true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry, connect, detect)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry,
	connect project.Connector, detect project.GuestDetector,
) (int, error) {
	fs := pflag.NewFlagSet("rsync", pflag.ContinueOnError)
	chown := project.Negatable(fs, "rsync-chown", false, "Use rsync to modify ownership")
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

	code := 0
	err = sel.RunBatch(ctx, false, func(ctx context.Context, m *core.Machine) (err error) {
		st, err := m.State(ctx)
		if err != nil {
			return err //nolint:wrapcheck // already names the machine
		}
		if st.ID != project.Running {
			m.UI().Error(notReady)
			code = 1
			return nil
		}
		c, err := project.Connect(inv, m, connect)
		if err != nil {
			return err //nolint:wrapcheck // already names the machine
		}
		defer func() {
			if closeErr := c.Close(); err == nil && closeErr != nil {
				err = fmt.Errorf("close the connection to machine %q: %w", m.Name(), closeErr)
			}
		}()
		ready, err := c.Ready(ctx)
		if err != nil {
			return err //nolint:wrapcheck // the communicator says what failed
		}
		if !ready {
			m.UI().Error(notReady)
			code = 1
			return nil
		}
		folders, err := syncedfolder.Remembered(m)
		if err != nil || len(folders) == 0 {
			return err //nolint:wrapcheck // already names the machine
		}
		target, err := project.FolderTarget(ctx, inv, m, c, detect)
		if err != nil {
			return err //nolint:wrapcheck // already names the machine
		}
		// The state directory, which rsync leaves out, is the project's.
		rsync := syncedfolder.NewRsync(syncedfolder.Options{Platform: sel.Platform(m), Runner: inv.Runner})
		for _, f := range folders {
			if chown.Given {
				f.Ownership = chown.Value
			}
			if err := rsync.Sync(ctx, target, f); err != nil {
				return err //nolint:wrapcheck // already a message for the user
			}
		}
		return nil
	})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	return code, nil
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package external

import (
	"context"
	"fmt"
	"slices"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// snapshotter is the core.Snapshotter of a plugin that keeps snapshots.
type snapshotter struct{ p *provider }

// Snapshots returns the names of the snapshots, parents before children.
func (s snapshotter) Snapshots(ctx context.Context) ([]string, error) {
	if s.p.m.ID() == "" {
		return nil, nil
	}
	return s.p.snapshotNames(ctx)
}

func (p *provider) snapshotNames(ctx context.Context) ([]string, error) {
	var got []string
	err := p.call(ctx, question, "list the snapshots", nil, func(ctx context.Context, x Plugin, m *machine) (err error) {
		got, err = x.Snapshots(ctx, m)
		return err
	})
	return got, err
}

// snapshotRequest is the snapshot the action is about.
func snapshotRequest(r *action.Run) (core.SnapshotRequest, error) {
	req, _ := core.SnapshotKey.Get(r)
	if req.Name == "" {
		return req, ErrSnapshotName
	}
	return req, nil
}

func (p *provider) requireSnapshot(ctx context.Context, s *session, name string) error {
	names, err := p.snapshotNames(ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(names, name) {
		return ErrSnapshotNotFound.With("snapshot_name", name).With("machine", s.m.Name())
	}
	return nil
}

// snapshotSaveChain is Vagrant's action_snapshot_save. Whether a snapshot of the
// name is replaced is for the command to decide.
func (p *provider) snapshotSaveChain() action.Chain {
	return action.Chain{p.prepareExisting("prepare_snapshot_save"),
		step("snapshot_save", func(ctx context.Context, r *action.Run, s *session) error {
			req, err := snapshotRequest(r)
			if err != nil {
				return err
			}
			u := s.m.UI()
			u.Info(fmt.Sprintf("Snapshotting the machine as '%s'...", req.Name))
			err = p.do(ctx, "take the snapshot",
				func(ctx context.Context, x Plugin, m *machine) error { return x.SaveSnapshot(ctx, m, req.Name) })
			if err != nil {
				return err
			}
			u.Success("Snapshot saved! You can restore the snapshot at any time by\n" +
				"using `vgo snapshot restore`. You can delete it using\n" +
				"`vgo snapshot delete`.")
			return nil
		}),
	}
}

// snapshotDeleteChain is Vagrant's action_snapshot_delete.
func (p *provider) snapshotDeleteChain() action.Chain {
	return action.Chain{p.prepareExisting("prepare_snapshot_delete"),
		step("snapshot_delete", func(ctx context.Context, r *action.Run, s *session) error {
			req, err := snapshotRequest(r)
			if err != nil {
				return err
			}
			if err := p.requireSnapshot(ctx, s, req.Name); err != nil {
				return err
			}
			return p.removeSnapshot(ctx, s, req.Name)
		}),
	}
}

func (p *provider) removeSnapshot(ctx context.Context, s *session, name string) error {
	u := s.m.UI()
	u.Info(fmt.Sprintf("Deleting the snapshot '%s'...", name))
	err := p.do(ctx, "delete the snapshot",
		func(ctx context.Context, x Plugin, m *machine) error { return x.DeleteSnapshot(ctx, m, name) })
	if err != nil {
		return err
	}
	u.Success("Snapshot deleted!")
	return nil
}

// snapshotRestoreChain is Vagrant's action_snapshot_restore: the machine is
// turned off, put back as the snapshot has it, and started unless asked not to.
func (p *provider) snapshotRestoreChain() action.Chain {
	return action.Chain{
		p.prepareRestore(),
		p.halt(),
		step("snapshot_restore", func(ctx context.Context, r *action.Run, s *session) error {
			req, err := snapshotRequest(r)
			if err != nil {
				return err
			}
			s.m.UI().Info(fmt.Sprintf("Restoring the snapshot '%s'...", req.Name))
			return p.do(ctx, "restore the snapshot",
				func(ctx context.Context, x Plugin, m *machine) error { return x.RestoreSnapshot(ctx, m, req.Name) })
		}),
		// This is what makes "snapshot pop" of a restore.
		step("snapshot_delete_restored", func(ctx context.Context, r *action.Run, s *session) error {
			req, err := snapshotRequest(r)
			if err != nil || !req.Delete {
				return err
			}
			return p.removeSnapshot(ctx, s, req.Name)
		}),
		branchOn("start_restored", func(r *action.Run) bool {
			req, _ := core.SnapshotKey.Get(r)
			return !req.NoStart
		}, action.Chain{p.prepareStart(), p.checkOutdated(), p.goOn()}, nil),
	}
}

// prepareRestore refuses, while the machine is still as it was, a snapshot that
// is not there and a configuration it could not be started with.
func (p *provider) prepareRestore() action.Step {
	return head("prepare_snapshot_restore", func(ctx context.Context, r *action.Run, next action.Next) error {
		s, err := open(r)
		if err != nil {
			return err
		}
		got, err := p.state(ctx)
		if err != nil {
			return err
		}
		if got == sdk.NotCreated {
			return ErrNoMachine
		}
		req, err := snapshotRequest(r)
		if err != nil {
			return err
		}
		if err := p.requireSnapshot(ctx, s, req.Name); err != nil {
			return err
		}
		if !req.NoStart {
			if err := p.checkConfiguration(ctx, s, request(r), true); err != nil {
				return err
			}
			p.warnIgnored(s.m)
		}
		// What runs now is thrown away, so the guest is not asked to shut down.
		core.ForceHaltKey.Set(r, true)
		return next(ctx)
	})
}

// prepareStart looks at what the restore left.
func (p *provider) prepareStart() action.Step {
	return around("prepare_start", func(ctx context.Context, r *action.Run, s *session, next action.Next) error {
		got, err := p.state(ctx)
		if err != nil {
			return err
		}
		if got == sdk.NotCreated {
			return p.badAnswer("a machine that is gone after a snapshot was restored")
		}
		foundKey.Set(r, got)
		return p.showProgress(ctx, s, fmt.Sprintf("Starting machine '%s'", s.m.Name()), phasesStart, next)
	})
}

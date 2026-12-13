// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui"
)

// Errors about snapshots.
var (
	ErrSnapshotName     = apperr.New("snapshot_name_required", "A snapshot needs a name.")
	ErrSnapshotNotFound = vagrantError("snapshot_not_found", "SnapshotNotFound",
		"The snapshot name `%{snapshot_name}` was not found for the\n"+
			"virtual machine `%{machine}`.")
	ErrNoMachine = vagrantError("vm_not_created", "VMNotCreatedError",
		"VM must be created before running this command. Run `vgo up` first.")
)

var _ core.Snapshotter = (*provider)(nil)

// Snapshots returns the names of the snapshots of the machine, parents before
// children.
func (p *provider) Snapshots(ctx context.Context) ([]string, error) {
	_, found, err := p.info(ctx)
	if err != nil || !found {
		return nil, err
	}
	d, err := p.driver(ctx)
	if err != nil {
		return nil, err
	}
	names, err := d.Snapshots(ctx, p.m.ID())
	if err != nil {
		return nil, fmt.Errorf("list the snapshots of the machine: %w", err)
	}
	return names, nil
}

// snapshotRequest is the snapshot the action is about.
func snapshotRequest(r *action.Run) (core.SnapshotRequest, error) {
	req, _ := core.SnapshotKey.Get(r)
	if req.Name == "" {
		return req, ErrSnapshotName
	}
	return req, nil
}

func requireSnapshot(ctx context.Context, s *session, name string) error {
	names, err := s.d.Snapshots(ctx, s.id())
	if err != nil {
		return err
	}
	if !slices.Contains(names, name) {
		return ErrSnapshotNotFound.With("snapshot_name", name).With("machine", s.m.Name())
	}
	return nil
}

// snapshotSaveChain is Vagrant's action_snapshot_save. Whether a snapshot of
// the name is replaced is for the command to decide.
func (p *provider) snapshotSaveChain() (action.Chain, bool) {
	return action.Chain{p.prepareExisting("prepare_snapshot_save"), p.saveSnapshot()}, true
}

func (p *provider) saveSnapshot() action.Step {
	return step("snapshot_save", func(ctx context.Context, r *action.Run, s *session) error {
		req, err := snapshotRequest(r)
		if err != nil {
			return err
		}
		u := s.m.UI()
		u.Info(fmt.Sprintf("Snapshotting the machine as '%s'...", req.Name))
		if err := s.d.TakeSnapshot(ctx, s.id(), req.Name); err != nil {
			return err
		}
		u.Success("Snapshot saved! You can restore the snapshot at any time by\n" +
			"using `vgo snapshot restore`. You can delete it using\n" +
			"`vgo snapshot delete`.")
		return nil
	})
}

// snapshotDeleteChain is Vagrant's action_snapshot_delete.
func (p *provider) snapshotDeleteChain() (action.Chain, bool) {
	return action.Chain{p.prepareExisting("prepare_snapshot_delete"), p.deleteSnapshot()}, true
}

func (p *provider) deleteSnapshot() action.Step {
	return step("snapshot_delete", func(ctx context.Context, r *action.Run, s *session) error {
		req, err := snapshotRequest(r)
		if err != nil {
			return err
		}
		if err := requireSnapshot(ctx, s, req.Name); err != nil {
			return err
		}
		return p.removeSnapshot(ctx, s, req.Name)
	})
}

func (p *provider) removeSnapshot(ctx context.Context, s *session, name string) error {
	u := s.m.UI()
	u.Info(fmt.Sprintf("Deleting the snapshot '%s'...", name))
	task := p.Progress.Start("Deleting the snapshot", 0, ui.Steps)
	err := s.d.DeleteSnapshot(ctx, s.id(), name, func(percent int) {
		task.Describe(fmt.Sprintf("Deleting the snapshot (%d%%)", percent))
	})
	task.Finish(err)
	if err != nil {
		return err
	}
	u.Success("Snapshot deleted!")
	return nil
}

// snapshotRestoreChain is Vagrant's action_snapshot_restore: the machine is
// turned off, put back as the snapshot has it, and started unless asked not to.
func (p *provider) snapshotRestoreChain() (action.Chain, bool) {
	start := append(action.Chain{p.prepareStart(), p.checkOutdated()}, p.startStopped()...)
	chain := append(action.Chain{p.prepareRestore()}, p.stopSteps()...)
	return append(chain,
		p.restoreSnapshot(),
		p.deleteRestored(),
		branchOn("start_restored", func(r *action.Run) bool {
			req, _ := core.SnapshotKey.Get(r)
			return !req.NoStart
		}, start, nil),
	), true
}

// prepareRestore refuses, while the machine is still as it was, a snapshot that
// is not there and a configuration it could not be started with. Whether the
// start boots or resumes is not known before the restore, so all of it is
// checked.
func (p *provider) prepareRestore() action.Step {
	return action.Step{ID: stepID("prepare_snapshot_restore"), New: func() action.Middleware {
		return middleware(func(ctx context.Context, r *action.Run, next action.Next) error {
			s, err := p.open(ctx, r)
			if err != nil {
				return err
			}
			state, err := p.State(ctx)
			if err != nil {
				return err
			}
			switch {
			case state.ID == core.StateNotCreated:
				return ErrNoMachine
			case string(state.ID) == stateInaccessible:
				return ErrInaccessible
			}
			req, err := snapshotRequest(r)
			if err != nil {
				return err
			}
			if err := requireSnapshot(ctx, s, req.Name); err != nil {
				return err
			}
			if !req.NoStart {
				if err := p.checkConfiguration(ctx, s, request(r), upStart{}); err != nil {
					return err
				}
			}
			// What runs now is thrown away, so the guest is not asked to shut down.
			core.ForceHaltKey.Set(r, true)
			return next(ctx)
		})
	}}
}

func (p *provider) restoreSnapshot() action.Step {
	return step("snapshot_restore", func(ctx context.Context, r *action.Run, s *session) error {
		req, err := snapshotRequest(r)
		if err != nil {
			return err
		}
		s.m.UI().Info(fmt.Sprintf("Restoring the snapshot '%s'...", req.Name))
		task := p.Progress.Start("Restoring the snapshot", 0, ui.Steps)
		err = s.d.RestoreSnapshot(ctx, s.id(), req.Name, func(percent int) {
			task.Describe(fmt.Sprintf("Restoring the snapshot (%d%%)", percent))
		})
		task.Finish(err)
		if err != nil {
			return err
		}
		return p.warnRestoredShares(ctx, s)
	})
}

// warnRestoredShares says that a machine restored with its memory can reach the
// folders it could when the snapshot was taken: they cannot be changed until it
// is turned off.
func (p *provider) warnRestoredShares(ctx context.Context, s *session) error {
	info, err := s.d.Info(ctx, s.id())
	if err != nil {
		return err
	}
	if is(vmState(info), stateSaved, stateAbortedSaved) && len(info.Shares) > 0 {
		s.m.UI().Warn("This snapshot was taken while the machine ran, so it has the shared\n" +
			"folders of that time: " + strings.Join(info.Shares, ", ") + ".\n" +
			"Run `vgo reload` to use the ones of the Vagrantfile.")
	}
	return nil
}

// deleteRestored is what makes "snapshot pop" of a restore.
func (p *provider) deleteRestored() action.Step {
	return step("snapshot_delete_restored", func(ctx context.Context, r *action.Run, s *session) error {
		req, err := snapshotRequest(r)
		if err != nil || !req.Delete {
			return err
		}
		return p.removeSnapshot(ctx, s, req.Name)
	})
}

// prepareStart looks at what the restore left: a snapshot of a running machine
// is resumed, one of a stopped machine is booted.
func (p *provider) prepareStart() action.Step {
	return around("prepare_start", func(ctx context.Context, r *action.Run, s *session, next action.Next) error {
		state, err := s.current(ctx)
		if err != nil {
			return err
		}
		at := upStart{saved: is(state, stateSaved, stateAbortedSaved)}
		upStartKey.Set(r, at)
		phases := int64(phasesBoot)
		if at.saved {
			phases = phasesSaved
		}
		return p.showProgress(ctx, s, fmt.Sprintf("Starting machine '%s'", s.m.Name()), phases, next)
	})
}

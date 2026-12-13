// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package hyperv

import (
	"context"
	"fmt"
	"slices"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

var _ core.Snapshotter = (*provider)(nil)

// The actions of the snapshot script.
const (
	snapshotList    = "list"
	snapshotSave    = "save"
	snapshotRestore = "restore"
	snapshotDelete  = "delete"
)

type snapshotInput struct {
	VM     string `json:"vm"`
	Action string `json:"action"`
	Name   string `json:"name"`
}

func (p *provider) snapshot(ctx context.Context, what, name string, out any) error {
	return p.call(ctx, scriptSnapshot, snapshotInput{VM: p.m.ID(), Action: what, Name: name}, out)
}

func (p *provider) snapshotNames(ctx context.Context) ([]string, error) {
	var got struct {
		Names []string `json:"names"`
	}
	if err := p.snapshot(ctx, snapshotList, "", &got); err != nil {
		return nil, fmt.Errorf("list the snapshots of the machine: %w", err)
	}
	return got.Names, nil
}

// Snapshots returns the names of the checkpoints of the machine, the oldest
// first, so parents come before children.
func (p *provider) Snapshots(ctx context.Context) ([]string, error) {
	got, err := p.status(ctx, false)
	if err != nil || got.State == string(core.StateNotCreated) {
		return nil, err
	}
	return p.snapshotNames(ctx)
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
			if err := p.snapshot(ctx, snapshotSave, req.Name, nil); err != nil {
				return fmt.Errorf("take the snapshot: %w", err)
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
	if err := p.snapshot(ctx, snapshotDelete, name, nil); err != nil {
		return fmt.Errorf("delete the snapshot: %w", err)
	}
	u.Success("Snapshot deleted!")
	return nil
}

// snapshotRestoreChain is Vagrant's action_snapshot_restore: the machine is
// turned off, put back as the snapshot has it, and started unless asked not to.
func (p *provider) snapshotRestoreChain() action.Chain {
	start := append(action.Chain{p.prepareStart(), p.checkOutdated()}, p.startStopped()...)
	chain := append(action.Chain{p.prepareRestore()}, p.stopSteps()...)
	return append(chain,
		step("snapshot_restore", func(ctx context.Context, r *action.Run, s *session) error {
			req, err := snapshotRequest(r)
			if err != nil {
				return err
			}
			s.m.UI().Info(fmt.Sprintf("Restoring the snapshot '%s'...", req.Name))
			if err := p.snapshot(ctx, snapshotRestore, req.Name, nil); err != nil {
				return fmt.Errorf("restore the snapshot: %w", err)
			}
			return nil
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
		}, start, nil),
	)
}

// prepareRestore refuses, while the machine is still as it was, a snapshot that
// is not there and a configuration it could not be started with.
func (p *provider) prepareRestore() action.Step {
	return head("prepare_snapshot_restore", func(ctx context.Context, r *action.Run, next action.Next) error {
		s, err := open(r)
		if err != nil {
			return err
		}
		got, err := p.status(ctx, false)
		if err != nil {
			return err
		}
		if got.State == string(core.StateNotCreated) {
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
			if err := p.checkConfiguration(ctx, s, request(r), upStart{}); err != nil {
				return err
			}
		}
		// What runs now is thrown away, so the guest is not asked to shut down.
		core.ForceHaltKey.Set(r, true)
		return next(ctx)
	})
}

// prepareStart looks at what the restore left: a checkpoint of a running machine
// is resumed, one of a stopped machine is booted.
func (p *provider) prepareStart() action.Step {
	return around("prepare_start", func(ctx context.Context, r *action.Run, s *session, next action.Next) error {
		got, err := p.status(ctx, false)
		if err != nil {
			return err
		}
		at := upStart{saved: got.State == stateSaved}
		upStartKey.Set(r, at)
		phases := int64(phasesBoot)
		if at.saved {
			phases = phasesSaved
		}
		return p.showProgress(ctx, s, fmt.Sprintf("Starting machine '%s'", s.m.Name()), phases, next)
	})
}

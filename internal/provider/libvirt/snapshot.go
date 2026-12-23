// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package libvirt

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

var _ core.Snapshotter = (*provider)(nil)

// snapshot runs one command of virsh about the snapshots of the machine.
func (p *provider) snapshot(ctx context.Context, command string, options ...string) error {
	rec, err := p.existing()
	if err != nil {
		return err
	}
	v, err := p.virsh(rec.URI)
	if err != nil {
		return err
	}
	return v.power(ctx, command, rec.UUID, options...)
}

func (p *provider) snapshotNames(ctx context.Context) ([]string, error) {
	rec, err := p.existing()
	if err != nil {
		return nil, err
	}
	v, err := p.virsh(rec.URI)
	if err != nil {
		return nil, err
	}
	names, err := v.lines(ctx, "snapshot-list", arg("domain", rec.UUID), "--name", "--topological")
	if err != nil {
		return nil, fmt.Errorf("list the snapshots of the machine: %w", err)
	}
	return names, nil
}

// Snapshots returns the names of the snapshots of the machine, ordered
// so that parents come before children.
func (p *provider) Snapshots(ctx context.Context) ([]string, error) {
	got, err := p.status(ctx)
	if err != nil || got == string(core.StateNotCreated) {
		return nil, err
	}
	return p.snapshotNames(ctx)
}

// newSnapshotName is what a new snapshot may be called. libvirt keeps a file with
// the name, and QEMU makes a job ID of it. One made with other tools may be
// called otherwise, and can be restored and deleted.
var newSnapshotName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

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
			if !newSnapshotName.MatchString(req.Name) {
				return ErrSnapshotName
			}
			state, err := p.status(ctx)
			if err != nil {
				return err
			}
			if state == stateSaved {
				return ErrSnapshotSuspended.With("name", s.m.Name())
			}
			u := s.m.UI()
			u.Info(fmt.Sprintf("Snapshotting the machine as '%s'...", req.Name))
			if err := p.snapshot(ctx, "snapshot-create-as", arg("name", req.Name)); err != nil {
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
	if err := p.snapshot(ctx, "snapshot-delete", arg("snapshotname", name)); err != nil {
		return fmt.Errorf("delete the snapshot: %w", err)
	}
	u.Success("Snapshot deleted!")
	return nil
}

// snapshotRestoreChain is Vagrant's action_snapshot_restore: the machine is
// turned off, put back as the snapshot has it, and started unless asked not to.
func (p *provider) snapshotRestoreChain() action.Chain {
	start := action.Chain{
		p.prepareStart(), p.checkOutdated(),
		branchUp("start_as_restored", func(s upStart) bool { return s.running },
			action.Chain{p.waitForMachine(), p.provision()}, p.startStopped()),
	}
	chain := append(action.Chain{p.prepareRestore()}, p.stopSteps()...)
	return append(chain,
		step("snapshot_restore", func(ctx context.Context, r *action.Run, s *session) error {
			req, err := snapshotRequest(r)
			if err != nil {
				return err
			}
			s.m.UI().Info(fmt.Sprintf("Restoring the snapshot '%s'...", req.Name))
			v, err := p.virsh(s.rec.URI)
			if err != nil {
				return err
			}
			// A snapshot of a running machine starts it.
			if err = p.activate(ctx, v, s.rec.UUID); err != nil {
				return err
			}
			if err = p.snapshot(ctx, "snapshot-revert", arg("snapshotname", req.Name)); err != nil {
				return fmt.Errorf("restore the snapshot: %w", err)
			}
			got, err := p.status(ctx)
			if err != nil || !req.NoStart || got != stateRunning {
				return err
			}
			return p.power(ctx, s, powerSave, "--running")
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
		got, err := p.status(ctx)
		if err != nil {
			return err
		}
		if got == string(core.StateNotCreated) {
			return ErrNoMachine
		}
		if err = p.openRecord(ctx, s); err != nil {
			return err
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

// prepareStart looks at what the restore left: a snapshot of a running machine
// runs already, one of a stopped machine is booted.
func (p *provider) prepareStart() action.Step {
	return around("prepare_start", func(ctx context.Context, r *action.Run, s *session, next action.Next) error {
		got, err := p.status(ctx)
		if err != nil {
			return err
		}
		at := upStart{saved: got == stateSaved, running: got == stateRunning, paused: got == statePaused}
		upStartKey.Set(r, at)
		phases := int64(phasesBoot)
		switch {
		case at.running, at.paused:
			phases = phasesPaused
		case at.saved:
			phases = phasesSaved
		}
		s.started = at.running
		return p.showProgress(ctx, s, fmt.Sprintf("Starting machine '%s'", s.m.Name()), phases, next)
	})
}

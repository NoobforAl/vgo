// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

// Linked clones (ADR-051). A box is imported once, as a machine that is never
// started: the master. The machines of the user are clones of a snapshot of it,
// and store only what they change.
//
// The disk of the master is part of every clone, so vgo never deletes a master
// that was cloned.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
	"github.com/NoobforAl/vgo/internal/state"
)

const (
	// masterSuffix marks the masters in the list of VirtualBox.
	masterSuffix = "_vgo_master"
	// masterSnapshot is what machines are cloned from unless
	// linked_clone_snapshot names another snapshot.
	masterSnapshot = "base"
)

// masterRecord is the file box.MasterFile in the directory of a box. It goes
// with the box, so a box that is added again gets a new master.
type masterRecord struct {
	Name string `json:"name"`
	// ID is empty until the master can be cloned. A record without one is what
	// a run that was killed left: nothing depends on that machine yet.
	ID string `json:"id,omitempty"`
}

func readMaster(dir string) (masterRecord, error) {
	var rec masterRecord
	data, err := os.ReadFile(filepath.Join(dir, box.MasterFile))
	if errors.Is(err, fs.ErrNotExist) {
		return rec, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &rec)
	}
	if err != nil {
		return rec, fmt.Errorf("read the record of the master VM: %w", err)
	}
	return rec, nil
}

func writeMaster(dir string, rec masterRecord) error {
	data, err := json.Marshal(rec)
	if err == nil {
		err = state.WriteFileAtomic(filepath.Join(dir, box.MasterFile), data, 0o600)
	}
	if err != nil {
		return fmt.Errorf("record the master VM: %w", err)
	}
	return nil
}

// linkedClone reports whether the machine is to be a linked clone.
func (s *session) linkedClone() bool {
	vb := s.m.Config().VM.VirtualBox
	return vb != nil && vb.LinkedClone.V
}

// lockMaster keeps other runs away from the master of the box.
func (p *provider) lockMaster(ctx context.Context, s *session) (*state.Lock, error) {
	b := s.box
	sum := sha256.Sum256([]byte(strings.Join([]string{b.Name, b.Version, b.Provider, b.Architecture}, "\x00")))
	name := "virtualbox-master-" + hex.EncodeToString(sum[:16])
	lock, err := p.Home.TryLock(name)
	if errors.Is(err, state.ErrLocked) {
		s.m.UI().Info("Waiting for another run of vgo that uses the master VM of this box...")
		wait, cancel := interruptible(ctx)
		defer cancel()
		lock, err = p.Home.Lock(wait, name)
	}
	if err != nil {
		return nil, orInterrupted(ctx, fmt.Errorf("lock the master VM: %w", err))
	}
	return lock, nil
}

// clone makes the machine s.importing as a linked clone of the master of the
// box, which it makes first if there is none. All of it happens under one lock:
// parallel runs share one master, and none sees it half made.
func (p *provider) clone(ctx context.Context, s *session) (err error) {
	lock, err := p.lockMaster(ctx, s)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Unlock()) }()

	master, err := p.master(ctx, s)
	if err != nil {
		return err
	}
	if interrupted(ctx) {
		return action.ErrInterrupted
	}
	snapshot := masterSnapshot
	if name, ok := s.m.Config().VM.VirtualBox.LinkedCloneSnapshot.Get(); ok && name != "" {
		snapshot = name
	}
	if err := ensureSnapshot(ctx, s.d, master, snapshot); err != nil {
		return err
	}
	s.m.UI().Info("Cloning VM...")
	s.task.Describe("Cloning the master VM")
	s.importing = p.uniqueName("temp_clone")
	return s.d.CloneLinked(ctx, master, snapshot, s.importing, func(percent int) {
		s.task.Describe(fmt.Sprintf("Cloning the master VM (%d%%)", percent))
	})
}

// ensureSnapshot takes the snapshot of the master if it is not there, as
// Vagrant does.
func ensureSnapshot(ctx context.Context, d *driver.Driver, master, name string) error {
	names, err := d.Snapshots(ctx, master)
	if err != nil || slices.Contains(names, name) {
		return err
	}
	return d.TakeSnapshot(ctx, master, name)
}

// master returns the ID of the master of the box. The caller holds the lock.
func (p *provider) master(ctx context.Context, s *session) (string, error) {
	rec, err := readMaster(s.box.Dir)
	if err != nil {
		// Its machine, if any, stays: clones may need it.
		s.m.UI().Warn(fmt.Sprintf("A new master VM is made: %v", err))
		rec = masterRecord{}
	}
	switch {
	case rec.ID != "":
		_, err := s.d.Info(ctx, rec.ID)
		if err == nil {
			return rec.ID, nil
		}
		if !errors.Is(err, driver.ErrVMNotFound) {
			return "", err
		}
		s.m.UI().Warn("The master VM of this box is no longer in VirtualBox. A new one is made.")
	case strings.Contains(rec.Name, masterSuffix+"_"):
		if err := removeUnfinishedMaster(ctx, s.d, rec.Name); err != nil {
			return "", fmt.Errorf("remove the unfinished master VM '%s' of an earlier run: %w", rec.Name, err)
		}
	}
	return p.makeMaster(ctx, s)
}

// makeMaster imports the box as a new master and takes the snapshot that
// machines are cloned from. A master that is not finished is removed.
func (p *provider) makeMaster(ctx context.Context, s *session) (id string, err error) {
	u := s.m.UI()
	u.Info("Preparing master VM for linked clones...")
	u.Detail("This is a one time operation. Once the master VM is prepared,\n" +
		"it will be used as a base for linked clones, making the creation\n" +
		"of new VMs take milliseconds on a modern system.")

	ovf := filepath.Join(s.box.Dir, appliance)
	plan, err := s.d.PlanImport(ctx, ovf)
	if err != nil {
		return "", err
	}
	name := p.uniqueName(plan.SuggestedName + masterSuffix)
	// Recorded first, so that the next run finds what a killed one left.
	if err = writeMaster(s.box.Dir, masterRecord{Name: name}); err != nil {
		return "", err
	}
	defer func() {
		if err == nil {
			return
		}
		if failed := removeUnfinishedMaster(context.WithoutCancel(ctx), s.d, name); failed != nil {
			u.Error(fmt.Sprintf("vgo could not remove the unfinished master VM '%s': %v\n"+
				"The next \"vgo up\" tries again.", name, failed))
		}
	}()

	err = s.d.Import(ctx, ovf, name, plan, func(percent int) {
		s.task.Describe(fmt.Sprintf("Importing the master VM (%d%%)", percent))
	})
	if err != nil {
		return "", err
	}
	if id, err = findVM(ctx, s.d, name); err != nil {
		return "", err
	}
	if id == "" {
		return "", ErrImportFailure.With("name", name)
	}
	if err = s.d.TakeSnapshot(ctx, id, masterSnapshot); err != nil {
		return "", err
	}
	if err = writeMaster(s.box.Dir, masterRecord{Name: name, ID: id}); err != nil {
		return "", err
	}
	return id, nil
}

// removeUnfinishedMaster deletes a master that never got its ID recorded, and
// so was never cloned. VirtualBox is asked all the same.
func removeUnfinishedMaster(ctx context.Context, d *driver.Driver, name string) error {
	id, err := findVM(ctx, d, name)
	if err != nil || id == "" {
		return err
	}
	if err := checkNoClones(ctx, d, id); err != nil {
		return err
	}
	if err := d.Delete(ctx, id); err != nil && !errors.Is(err, driver.ErrVMNotFound) {
		return err
	}
	return nil
}

// checkNoClones refuses to delete a machine whose disks others build on.
// VirtualBox does not protect them: it keeps the disk, but unregisters the
// machine that the disk belongs to.
func checkNoClones(ctx context.Context, d *driver.Driver, id string) error {
	disks, err := d.ListHDDs(ctx)
	if err != nil {
		return fmt.Errorf("look for clones of the machine: %w", err)
	}
	clones := clonesOf(disks, id)
	if len(clones) == 0 {
		return nil
	}
	vms, err := d.ListVMs(ctx)
	if err != nil {
		return fmt.Errorf("look for clones of the machine: %w", err)
	}
	for _, vm := range vms {
		if i := slices.Index(clones, vm.UUID); i >= 0 {
			clones[i] = vm.Name
		}
	}
	return ErrHasClones.With("clones", " * "+strings.Join(clones, "\n * "))
}

// clonesOf returns the IDs of the other machines with a disk that builds on one
// of the machine.
func clonesOf(disks []driver.HDD, id string) []string {
	byID := make(map[string]driver.HDD, len(disks))
	for _, h := range disks {
		byID[h.UUID] = h
	}
	var out []string
	for _, h := range disks {
		// The bound is for a list that goes in circles.
		for parent, n := h.Parent, 0; parent != "" && n < len(disks); parent, n = byID[parent].Parent, n+1 {
			if !slices.Contains(byID[parent].Machines, id) {
				continue
			}
			for _, user := range h.Machines {
				if user != id && !slices.Contains(out, user) {
					out = append(out, user)
				}
			}
			break
		}
	}
	return out
}

// refuseClones ends "destroy" before the machine is turned off.
func (p *provider) refuseClones() action.Step {
	return step("check_clones", func(ctx context.Context, _ *action.Run, s *session) error {
		return checkNoClones(ctx, s.d, s.id())
	})
}

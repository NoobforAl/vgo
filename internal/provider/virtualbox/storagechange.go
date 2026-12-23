// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

// What is planned for each disk and DVD of the configuration, and for what is
// no longer in it.

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
)

// planRemoval takes away what vgo attached and the configuration no longer
// names.
func (st *storagePlan) planRemoval(rec diskRecord) {
	u := st.s.m.UI()
	if rec.Type == typeDVD {
		slot, _, attached := st.findUUID(rec.UUID)
		if attached {
			st.free(slot)
		}
		st.add(func(ctx context.Context) error {
			if attached {
				u.Warn(fmt.Sprintf("DVD '%s' is no longer configured. Removing it from the guest...", rec.Name))
				if err := st.s.d.Detach(ctx, st.s.id(), slot); err != nil {
					return err
				}
			}
			st.disposeImage(ctx, rec)
			return st.drop(rec)
		})
		return
	}

	slot, _, attached := st.findDisk(rec.UUID)
	h, registered := st.hdds[rec.UUID]
	switch {
	case attached && st.isPrimary(slot):
		// It became the disk the machine boots from, which is never removed.
		st.add(func(context.Context) error { return st.drop(rec) })
		return
	case registered && st.snapshotted(rec.UUID):
		u.Warn(fmt.Sprintf("Disk '%s' is no longer configured, but snapshots of the machine hold it.\n"+
			"It stays until they are deleted.", rec.Name))
		return
	}
	if attached {
		st.free(slot)
	}
	st.add(func(ctx context.Context) error {
		u.Warn(fmt.Sprintf("Disk '%s' is no longer configured. Removing and deleting it...", rec.Name))
		if attached {
			if err := st.s.d.Detach(ctx, st.s.id(), slot); err != nil {
				return err
			}
		}
		switch {
		case registered && rec.Created && !st.shared(h):
			if err := st.s.d.DeleteDisk(ctx, rec.UUID); err != nil {
				return err
			}
		case registered:
			u.Warn(fmt.Sprintf("Another machine holds the disk, so its file stays: %s", h.Location))
		case fileExists(rec.Path):
			u.Warn(fmt.Sprintf("VirtualBox does not know the disk, so its file stays: %s", rec.Path))
		}
		return st.drop(rec)
	})
}

func (st *storagePlan) planDVD(w wantedDisk) error {
	if !fileExists(w.path) {
		return ErrDisk.With("name", w.name).With("reason", fmt.Sprintf("the file %q does not exist", w.path))
	}
	rec, recorded := st.record(typeDVD, w.name)
	var old driver.Slot
	var replaced bool
	if recorded {
		old, _, replaced = st.findUUID(rec.UUID)
	}
	there, m, attached := st.find(func(m driver.Medium) bool { return st.samePath(m.Location, w.path) })
	if attached {
		if recorded && rec.UUID == m.UUID {
			return nil
		}
		st.add(func(ctx context.Context) error {
			if replaced && old != there {
				if err := st.s.d.Detach(ctx, st.s.id(), old); err != nil {
					return err
				}
				st.disposeImage(ctx, rec)
			}
			// An image somebody else put there is not vgo's to take away.
			if !w.own {
				return st.drop(diskRecord{Type: typeDVD, Name: w.name})
			}
			return st.put(dvdRecord(w, there, m.UUID))
		})
		return nil
	}
	slot := old
	if !replaced {
		var err error
		if slot, err = st.take(typeDVD); err != nil {
			return err
		}
	}
	st.add(func(ctx context.Context) error {
		st.s.m.UI().Detail(fmt.Sprintf("Attaching DVD '%s' to the guest...", w.name))
		if err := st.s.d.Attach(ctx, st.s.id(), slot, driver.DVDDrive, w.path); err != nil {
			return err
		}
		uuid, err := st.mediumAt(ctx, slot)
		if err != nil {
			return err
		}
		if recorded && !st.samePath(rec.Path, w.path) {
			st.disposeImage(ctx, rec)
		}
		return st.put(dvdRecord(w, slot, uuid))
	})
	return nil
}

func dvdRecord(w wantedDisk, s driver.Slot, uuid string) diskRecord {
	return diskRecord{
		Type: typeDVD, Name: w.name, UUID: uuid, Path: w.path,
		Controller: s.Controller, Port: s.Port, Device: s.Device, Created: w.own,
	}
}

// planPrimary grows the disk the machine boots from. It is grown as a copy, so
// that it stays as it is until the larger one is in its place.
func (st *storagePlan) planPrimary(w wantedDisk) error {
	slot, m, err := st.primary()
	if err != nil {
		return err
	}
	h, ok := st.hdds[m.UUID]
	if !ok {
		return ErrDisk.With("name", w.name).With("reason", "VirtualBox does not list the primary disk")
	}
	if w.extGiven && !strings.EqualFold(w.ext, h.Format) {
		st.s.m.UI().Warn(fmt.Sprintf("disk_ext of '%s' is not used: the primary disk comes from the box.", w.name))
	}
	grow, err := grows(w, h)
	if err != nil || !grow {
		return err
	}
	if err := st.checkGrowable(w, h); err != nil {
		return err
	}
	// The image of a linked clone is named after its ID; the disk it builds on
	// has the name of the box.
	name := baseName(st.hdds[st.base(h.UUID)].Location)
	path := filepath.Join(st.folder, name+".vdi")
	for n := 1; st.taken(path); n++ {
		path = filepath.Join(st.folder, name+"-"+strconv.Itoa(n)+".vdi")
	}
	st.planned = append(st.planned, path)
	st.need = add(st.need, uint64(max(w.size, 0)))
	st.add(func(ctx context.Context) error {
		_, err := st.growCopy(ctx, w, slot, h, path)
		return err
	})
	return nil
}

// planDisk looks for a disk where vgo put it, then by its name among what the
// machine holds, and else makes it.
func (st *storagePlan) planDisk(w wantedDisk) error {
	rec, recorded := st.record(typeDisk, w.name)
	var slot driver.Slot
	var m driver.Medium
	attached, owned := false, false
	if recorded {
		slot, m, attached = st.findDisk(rec.UUID)
		owned = attached
	}
	if !attached {
		// The disk of the box itself is not another disk of that name.
		_, primary, errPrimary := st.primary()
		slot, m, attached = st.find(func(m driver.Medium) bool {
			if errPrimary == nil && m.UUID == primary.UUID {
				return false
			}
			location := m.Location
			if h, ok := st.hdds[st.base(m.UUID)]; ok {
				location = h.Location
			}
			return isHardDisk(m) && baseName(location) == w.name
		})
	}
	if attached {
		return st.planAttached(w, slot, m, rec, owned)
	}
	if recorded {
		h, registered := st.hdds[rec.UUID]
		// A run that stopped while the disk was made recorded no ID.
		if !registered && rec.UUID == "" {
			h, registered = st.registeredAt(rec.Path)
		}
		if registered {
			return st.planReattach(w, rec, h)
		}
	}
	path := filepath.Join(st.folder, w.name+"."+w.ext)
	if st.taken(path) {
		return ErrDisk.With("name", w.name).With("reason", fmt.Sprintf(
			"there is a file at %q that vgo does not know as its own; move it away or use another name", path))
	}
	slot, err := st.take(typeDisk)
	if err != nil {
		return err
	}
	st.planned = append(st.planned, path)
	st.need = add(st.need, uint64(max(w.size, 0)))
	lost := recorded && rec.UUID != ""
	st.add(func(ctx context.Context) error {
		if lost {
			st.s.m.UI().Warn(fmt.Sprintf("Disk '%s' was deleted outside of vgo. A new, empty one is made.", w.name))
		}
		return st.create(ctx, w, slot, path)
	})
	return nil
}

// planAttached grows a disk the machine holds.
func (st *storagePlan) planAttached(w wantedDisk, slot driver.Slot, m driver.Medium, rec diskRecord, owned bool) error {
	h, ok := st.hdds[st.base(m.UUID)]
	if !ok {
		return ErrDisk.With("name", w.name).With("reason", "VirtualBox does not list the disk it attached")
	}
	if own := st.hdds[m.UUID]; st.cloned(own) {
		h = own // the disk below it is the master's
	}
	if owned && st.isPrimary(slot) {
		return ErrDisk.With("name", w.name).With("reason", "it is the primary disk now; set primary: true")
	}
	if owned && rec.Ext != w.ext {
		st.s.m.UI().Warn(fmt.Sprintf("Disk '%s' was made as %s and is not converted to %s.", w.name, rec.Ext, w.ext))
	}
	grow, err := grows(w, h)
	if err != nil || !grow {
		return err
	}
	if err := st.checkGrowable(w, h); err != nil {
		return err
	}
	var record *diskRecord
	if owned {
		record = &rec
	}
	return st.planGrow(w, slot, h, record)
}

// planGrow grows a disk other than the primary one: in place where VirtualBox
// can, and else as a VDI copy. record is nil for a disk vgo did not make.
func (st *storagePlan) planGrow(w wantedDisk, slot driver.Slot, h driver.HDD, record *diskRecord) error {
	u := st.s.m.UI()
	if h.Parent == "" && (h.Format == "VDI" || h.Format == "VHD") {
		st.need = add(st.need, uint64(max(w.size-h.CapacityMB<<20, 0)))
		st.add(func(ctx context.Context) error {
			u.Detail(fmt.Sprintf("Disk '%s' needs to be resized. Resizing disk...", w.name))
			return st.s.d.ResizeDisk(ctx, h.UUID, w.size)
		})
		return nil
	}
	// The name stays, which is how a disk vgo did not make is found again.
	path := filepath.Join(filepath.Dir(h.Location), baseName(h.Location)+".vdi")
	if h.Parent != "" {
		path = filepath.Join(st.folder, w.name+".vdi")
	}
	if st.taken(path) {
		return ErrDisk.With("name", w.name).With("reason", fmt.Sprintf(
			"resizing it needs the file %q, which exists; move it away", path))
	}
	st.planned = append(st.planned, path)
	st.need = add(st.need, uint64(max(w.size, 0)))
	st.add(func(ctx context.Context) error {
		uuid, err := st.growCopy(ctx, w, slot, h, path)
		if err != nil || record == nil {
			return err
		}
		next := *record
		next.UUID, next.Path = uuid, path
		return st.put(next)
	})
	return nil
}

// planReattach connects a disk vgo made and the machine does not hold.
func (st *storagePlan) planReattach(w wantedDisk, rec diskRecord, h driver.HDD) error {
	if st.shared(h) {
		return ErrDisk.With("name", w.name).With("reason", "another machine holds its file "+h.Location)
	}
	grow, err := grows(w, h)
	if err != nil {
		return err
	}
	if grow {
		if err = st.checkGrowable(w, h); err != nil {
			return err
		}
	}
	slot, err := st.take(typeDisk)
	if err != nil {
		return err
	}
	rec.UUID, rec.Path = h.UUID, h.Location
	rec.Controller, rec.Port, rec.Device = slot.Controller, slot.Port, slot.Device
	st.add(func(ctx context.Context) error {
		st.s.m.UI().Detail(fmt.Sprintf("Disk '%s' is not connected to the guest. Connecting it...", w.name))
		if err := st.s.d.Attach(ctx, st.s.id(), slot, driver.HardDisk, h.UUID); err != nil {
			return err
		}
		return st.put(rec)
	})
	if grow {
		return st.planGrow(w, slot, h, &rec)
	}
	return nil
}

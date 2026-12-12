// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

// The changes to the disks of a machine. A step that fails takes away only what
// it made itself.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
)

func (st *storagePlan) record(kind, name string) (diskRecord, bool) {
	i := slices.IndexFunc(st.records, func(r diskRecord) bool { return r.Type == kind && r.Name == name })
	if i < 0 {
		return diskRecord{}, false
	}
	return st.records[i], true
}

// put adds or replaces a record and writes the file.
func (st *storagePlan) put(rec diskRecord) error {
	st.records = slices.DeleteFunc(slices.Clone(st.records), func(r diskRecord) bool {
		return r.Type == rec.Type && r.Name == rec.Name
	})
	st.records = append(st.records, rec)
	return st.save()
}

// drop forgets a record and writes the file.
func (st *storagePlan) drop(rec diskRecord) error {
	st.records = slices.DeleteFunc(slices.Clone(st.records), func(r diskRecord) bool {
		return r.Type == rec.Type && r.Name == rec.Name
	})
	return st.save()
}

func (st *storagePlan) save() error {
	data, err := json.MarshalIndent(diskMeta{Machine: st.s.id(), Disks: st.records}, "", "  ")
	if err == nil {
		err = st.s.m.Data().WriteFile(diskMetaFile, data)
	}
	if err != nil {
		return fmt.Errorf("record the disks of the machine: %w", err)
	}
	return nil
}

// mediumAt returns the ID of what a device holds now.
func (st *storagePlan) mediumAt(ctx context.Context, s driver.Slot) (string, error) {
	info, err := st.s.d.Info(ctx, st.s.id())
	if err != nil {
		return "", err
	}
	for _, c := range info.Controllers {
		for _, m := range c.Media {
			if c.Name == s.Controller && m.Port == s.Port && m.Device == s.Device {
				return m.UUID, nil
			}
		}
	}
	return "", nil
}

// discard removes a disk file that this run made or began to make.
func (st *storagePlan) discard(ctx context.Context, path string) {
	ctx = context.WithoutCancel(ctx)
	// It fails for a file VirtualBox has not registered, which is removed below.
	_ = st.s.d.DeleteDisk(ctx, path)
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		st.s.m.UI().Warn(fmt.Sprintf("The unfinished disk %s could not be removed: %v", path, err))
	}
}

// disposeImage deletes a seed image vgo made, once nothing refers to it.
func (st *storagePlan) disposeImage(ctx context.Context, rec diskRecord) {
	// Only an image in the data of the machine is vgo's own.
	if !rec.Created || !st.samePath(filepath.Dir(rec.Path), st.s.m.Data().Dir()) {
		return
	}
	// VirtualBox refuses while a snapshot holds it, and then the file must stay.
	if err := st.s.d.ForgetDVD(ctx, rec.UUID); err != nil {
		return
	}
	if err := os.Remove(rec.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		st.s.m.UI().Warn(fmt.Sprintf("The old image %s could not be removed: %v", rec.Path, err))
	}
}

// vacant makes sure that nothing is where a disk is about to be made: what a
// failure removes there must be what this run made.
func vacant(path string) error {
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("make the disk %s: something is there already (%w)", path, errors.Join(fs.ErrExist, err))
	}
	return nil
}

// create makes a disk and attaches it. It is recorded before it is made, so
// that no run can leave a disk vgo does not know as its own.
func (st *storagePlan) create(ctx context.Context, w wantedDisk, slot driver.Slot, path string) error {
	st.s.m.UI().Detail(fmt.Sprintf("Disk '%s' not found in guest. Creating and attaching disk to guest...", w.name))
	rec := diskRecord{
		Type: typeDisk, Name: w.name, Path: path, Ext: w.ext, Created: true,
		Controller: slot.Controller, Port: slot.Port, Device: slot.Device,
	}
	if err := vacant(path); err != nil {
		return err
	}
	if err := st.put(rec); err != nil {
		return err
	}
	uuid, err := st.s.d.CreateDisk(ctx, path, w.size, strings.ToUpper(w.ext))
	if err != nil {
		st.discard(ctx, path)
		return errors.Join(err, st.drop(rec))
	}
	rec.UUID = uuid
	if err := st.put(rec); err != nil {
		return err
	}
	if err := st.s.d.Attach(ctx, st.s.id(), slot, driver.HardDisk, uuid); err != nil {
		// Still empty: nothing is lost with it. If it stays, the record does.
		if st.s.d.DeleteDisk(context.WithoutCancel(ctx), uuid) == nil {
			return errors.Join(err, st.drop(rec))
		}
		return err
	}
	return nil
}

// growCopy puts a larger copy of a disk in its place, and only then deletes the
// old one. It returns the ID of the copy.
func (st *storagePlan) growCopy(ctx context.Context, w wantedDisk, slot driver.Slot, old driver.HDD,
	path string,
) (string, error) {
	u := st.s.m.UI()
	u.Detail(fmt.Sprintf("Disk '%s' needs to be resized. Resizing disk...", w.name))
	if err := vacant(path); err != nil {
		return "", err
	}
	uuid, err := st.s.d.CloneDisk(ctx, old.UUID, path, "VDI")
	if err == nil {
		err = st.s.d.ResizeDisk(ctx, uuid, w.size)
	}
	if err != nil {
		st.discard(ctx, path)
		return "", err
	}
	if err = st.s.d.Attach(ctx, st.s.id(), slot, driver.HardDisk, uuid); err != nil {
		if back := st.restore(context.WithoutCancel(ctx), slot, old); back != nil {
			u.Error(fmt.Sprintf("Disk '%s' may not be attached. The original is at %s and was not changed;\n"+
				"attach it again in VirtualBox. A larger copy is at %s.", w.name, old.Location, path))
			return "", errors.Join(err, back)
		}
		st.discard(ctx, path)
		return "", err
	}
	// The larger disk is in place. The old one goes only if it is the machine's
	// own, in its folder.
	inside, err := filepath.Rel(st.folder, old.Location)
	if err != nil || !filepath.IsLocal(inside) || st.shared(old) {
		u.Detail("The disk before the resize is kept at " + old.Location)
		return uuid, nil
	}
	if err := st.s.d.DeleteDisk(ctx, old.UUID); err != nil {
		u.Warn(fmt.Sprintf("The disk before the resize could not be deleted: %v", err))
	}
	return uuid, nil
}

// restore makes sure the device holds the disk it held.
func (st *storagePlan) restore(ctx context.Context, slot driver.Slot, old driver.HDD) error {
	if have, err := st.mediumAt(ctx, slot); err == nil && have == old.UUID {
		return nil
	}
	return st.s.d.Attach(ctx, st.s.id(), slot, driver.HardDisk, old.UUID)
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

// config.vm.disk. Every change is planned before the first one is made. vgo
// detaches only what its record in the data of the machine says it attached,
// and deletes only disks and images it made.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
)

const (
	// diskMetaFile records what vgo attached to a machine.
	diskMetaFile = "disk_meta"
	// cloudInitDisk is the name of the DVD that holds the cloud-init seed.
	cloudInitDisk = "vgo-cloud_init-disk"

	typeDisk = "disk"
	typeDVD  = "dvd"
)

var (
	// ErrDisk means a configured disk cannot be set up.
	ErrDisk = apperr.New("virtualbox_disk", "The disk '%{name}' cannot be configured: %{reason}.")
	// ErrDiskShrink means the configured size is below the size of the disk.
	ErrDiskShrink = apperr.New("virtualbox_disk_shrink",
		"VirtualBox cannot shrink disks. The disk '%{name}' holds %{current} MB and the\n"+
			"configuration asks for %{wanted} MB. Set a size of at least %{current} MB.")
	// ErrDiskControllers means the machine has no controller to attach to.
	ErrDiskControllers = vagrantError("virtualbox_disks_no_supported_controllers",
		"VirtualBoxDisksNoSupportedControllers",
		"vgo was unable to detect a disk controller with any of the\n"+
			"following supported types:\n\n%{supported_types}\n\n"+
			"Please add one of the supported controller types in order to use the\n"+
			"disk configuration feature.")
	// ErrDiskLimit means the controller has no free device left.
	ErrDiskLimit = vagrantError("virtualbox_disks_defined_exceed_limit", "VirtualBoxDisksDefinedExceedLimit",
		"VirtualBox only allows up to %{limit} disks to be attached to the\n"+
			"storage controller '%{name}'. Please remove some disks from your disk\n"+
			"configuration, or attach a new storage controller.")
	// ErrDiskPrimary means there is no disk where the primary one is.
	ErrDiskPrimary = vagrantError("virtualbox_disks_primary_not_found", "VirtualBoxDisksPrimaryNotFound",
		"vgo was not able to detect a primary disk attached to the main\n"+
			"controller. Disks require that the primary disk be attached to the first\n"+
			"port of the main controller in order to manage it.")
	// ErrDiskRecord means vgo cannot tell which disks are its own.
	ErrDiskRecord = apperr.New("virtualbox_disk_record",
		"vgo cannot read its record of the disks it attached, %{path}: %{reason}.")
)

// unsupportedDisks lists the disks "up" cannot carry out.
func unsupportedDisks(vm *config.VM, add func(source.Pos, string, ...any)) {
	for _, d := range vm.Disks {
		refuse := func(what string) { add(d.Pos, "config.vm.disk %q: %s", d.Name.V, what) }
		switch d.Type {
		case typeDisk:
			if d.File.State == config.Set {
				refuse("file is only for a dvd; vgo creates the file of a disk itself")
			}
			if d.Size.V < 1<<20 {
				refuse("a size below 1 MB")
			}
		case typeDVD:
			if d.Size.State == config.Set {
				refuse("size is only for a disk")
			}
			if d.DiskExt.Pos != d.Pos {
				refuse("disk_ext is only for a disk")
			}
		default:
			refuse(d.Type + " disks")
		}
		if len(d.ProviderConfig[Name]) > 0 {
			refuse("options for virtualbox")
		}
		if d.Name.V == cloudInitDisk {
			refuse("the name is the one vgo uses for cloud-init")
		}
	}
}

// wantedDisk is a disk or DVD the machine should have.
type wantedDisk struct {
	kind, name string
	size       int64  // of a disk, in bytes
	ext        string // of a disk
	extGiven   bool
	primary    bool
	path       string // of a DVD: the image
	own        bool   // vgo made the image
}

func (p *provider) wantedDisks(cfg *config.Config, seed string) ([]wantedDisk, error) {
	var out []wantedDisk
	for _, d := range cfg.VM.Disks {
		w := wantedDisk{kind: d.Type, name: d.Name.V}
		if d.Type == typeDVD {
			path, err := p.expand(d.File.V)
			if err != nil {
				return nil, err
			}
			w.path = filepath.Clean(path)
		} else {
			w.size, w.primary = d.Size.V, d.Primary.V
			w.ext, w.extGiven = d.DiskExt.V, d.DiskExt.Pos != d.Pos
		}
		out = append(out, w)
	}
	if seed != "" {
		out = append(out, wantedDisk{kind: typeDVD, name: cloudInitDisk, path: seed, own: true})
	}
	return out, nil
}

// diskRecord is a medium vgo attached to the machine.
type diskRecord struct {
	Type       string `json:"type"` // "disk" or "dvd"
	Name       string `json:"name"`
	UUID       string `json:"uuid,omitempty"`
	Path       string `json:"path"`
	Controller string `json:"controller"`
	Port       int    `json:"port"`
	Device     int    `json:"device"`
	// Created says that vgo made the file, and so may delete it.
	Created bool   `json:"created"`
	Ext     string `json:"ext,omitempty"`
}

type diskMeta struct {
	Machine string       `json:"machine"`
	Disks   []diskRecord `json:"disks"`
}

// loadDisks returns what the record says about this machine.
func loadDisks(s *session) ([]diskRecord, error) {
	data, err := s.m.Data().ReadFile(diskMetaFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var meta diskMeta
	if err == nil {
		err = json.Unmarshal(data, &meta)
	}
	if err != nil {
		return nil, ErrDiskRecord.With("path", filepath.Join(s.m.Data().Dir(), diskMetaFile)).
			With("reason", err.Error())
	}
	// A record of an earlier machine says nothing about this one.
	if meta.Machine != s.id() {
		return nil, nil
	}
	return meta.Disks, nil
}

// deleteDetached deletes the disks vgo made that the machine no longer held,
// such as after the restore of an older snapshot: deleting the machine leaves
// them. A file is deleted only while it is the very disk the record names.
func deleteDetached(ctx context.Context, s *session, records []diskRecord) {
	for _, r := range records {
		if r.Type != typeDisk || !r.Created || r.UUID == "" || !fileExists(r.Path) {
			continue
		}
		found, err := s.d.DiskInfo(ctx, r.Path)
		if err == nil && found.UUID != r.UUID {
			continue
		}
		if err == nil {
			err = s.d.DeleteDisk(ctx, r.Path)
		}
		if err != nil {
			s.m.UI().Warn(fmt.Sprintf("The disk %s could not be deleted and is kept: %v", r.Path, err))
		}
	}
}

// configureStorage makes the disks and DVDs of a machine that is off what the
// configuration says.
func (p *provider) configureStorage() action.Step {
	return step("disks", func(ctx context.Context, r *action.Run, s *session) error {
		seed, _ := cloudInitKey.Get(r)
		want, err := p.wantedDisks(s.m.Config(), seed)
		if err != nil {
			return err
		}
		records, err := loadDisks(s)
		if err != nil || (len(want) == 0 && len(records) == 0) {
			return err
		}
		s.task.Describe("Configuring disks")
		s.m.UI().Info("Configuring storage mediums...")
		st, err := p.readStorage(ctx, s, records)
		if err != nil {
			return err
		}
		if err := st.plan(want); err != nil {
			return err
		}
		if err := p.checkStorageSpace(r, s, st); err != nil {
			return err
		}
		for _, change := range st.changes {
			if interrupted(ctx) {
				return action.ErrInterrupted
			}
			if err := change(ctx); err != nil {
				return orInterrupted(ctx, err)
			}
		}
		return nil
	})
}

// checkStorageSpace warns when the planned disks can outgrow the drive
// (ADR-028), before the first of them is made.
func (p *provider) checkStorageSpace(r *action.Run, s *session, st *storagePlan) error {
	if st.need == 0 {
		return nil
	}
	free, err := p.Platform.DiskFree(existing(st.folder))
	if err != nil {
		return fmt.Errorf("find the free disk space: %w", err)
	}
	if st.need <= free {
		return nil
	}
	ignore, _ := core.IgnoreDiskSpaceKey.Get(r)
	ok, err := confirmSpace(s.m.UI(), ignore, shortage{
		action: "configure the disks of the machine", need: st.need, free: free, path: st.folder,
	})
	if err != nil {
		return err
	}
	if !ok {
		return ErrDiskSpace.With("need", size(st.need)).With("free", size(free)).With("path", st.folder)
	}
	return nil
}

// readStorage asks VirtualBox what the machine has.
func (p *provider) readStorage(ctx context.Context, s *session, records []diskRecord) (*storagePlan, error) {
	info, err := s.d.Info(ctx, s.id())
	if err != nil {
		return nil, err
	}
	list, err := s.d.ListHDDs(ctx)
	if err != nil {
		return nil, err
	}
	st := &storagePlan{
		s: s, windows: p.Platform.OS == "windows", folder: filepath.Dir(info.CfgFile),
		all: info.Controllers, hdds: map[string]driver.HDD{}, used: map[driver.Slot]bool{},
		gone: map[driver.Slot]bool{}, records: records,
	}
	for _, h := range list {
		st.hdds[h.UUID] = h
	}
	// VirtualBox can forget a disk that no machine holds. Its file says which
	// disk it is.
	for _, r := range records {
		if _, known := st.hdds[r.UUID]; known || r.Type != typeDisk || !fileExists(r.Path) {
			continue
		}
		// A file that cannot be read stays unknown, and is not written over.
		if h, err := s.d.DiskInfo(ctx, r.Path); err == nil {
			st.hdds[h.UUID] = h
		}
	}
	for _, c := range info.Controllers {
		for _, m := range c.Media {
			st.used[driver.Slot{Controller: c.Name, Port: m.Port, Device: m.Device}] = true
		}
		if _, ok := buses[c.Type]; ok {
			st.supported = append(st.supported, c)
		}
	}
	// VirtualBox boots from the first of IDE, SATA and SCSI with a disk.
	slices.SortStableFunc(st.supported, func(a, b driver.Controller) int {
		return buses[a.Type].priority - buses[b.Type].priority
	})
	if !filepath.IsAbs(st.folder) {
		return nil, fmt.Errorf("VirtualBox did not say where the machine %s is", s.id())
	}
	return st, nil
}

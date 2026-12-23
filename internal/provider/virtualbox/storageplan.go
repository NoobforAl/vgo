// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

// The planning of the changes to the disks of a machine. Nothing here changes
// anything: what cannot be done is an error while the machine is as it was.

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
)

// bus is what a kind of storage controller can do.
type bus struct {
	priority int // the order VirtualBox boots in
	devices  int // on each port
}

// buses are the controllers vgo attaches to, by the type VirtualBox reports.
var buses = map[string]bus{
	"PIIX4": {1, 2}, "PIIX3": {1, 2}, "ICH6": {1, 2},
	"IntelAhci": {2, 1},
	"LsiLogic":  {3, 1}, "LsiLogicSas": {3, 1}, "BusLogic": {3, 1}, "VirtioSCSI": {3, 1},
}

// storagePlan is what a machine has and what is going to be done to it.
type storagePlan struct {
	s              *session
	windows        bool
	folder         string // of the machine
	all, supported []driver.Controller
	hdds           map[string]driver.HDD
	used           map[driver.Slot]bool
	gone           map[driver.Slot]bool // devices a planned removal empties
	planned        []string             // files the changes are going to make
	records        []diskRecord

	changes []func(context.Context) error
	need    uint64 // the bytes the disks may take in addition
}

func (st *storagePlan) add(change func(context.Context) error) {
	st.changes = append(st.changes, change)
}

func (st *storagePlan) plan(want []wantedDisk) error {
	// What goes is planned first: it frees devices.
	for _, rec := range st.records {
		if !slices.ContainsFunc(want, func(w wantedDisk) bool { return w.kind == rec.Type && w.name == rec.Name }) {
			st.planRemoval(rec)
		}
	}
	for _, w := range want {
		var err error
		switch {
		case w.kind == typeDVD:
			err = st.planDVD(w)
		case w.primary:
			err = st.planPrimary(w)
		default:
			err = st.planDisk(w)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (st *storagePlan) find(match func(driver.Medium) bool) (driver.Slot, driver.Medium, bool) {
	for _, c := range st.all {
		for _, m := range c.Media {
			s := driver.Slot{Controller: c.Name, Port: m.Port, Device: m.Device}
			if !st.gone[s] && match(m) {
				return s, m, true
			}
		}
	}
	return driver.Slot{}, driver.Medium{}, false
}

func (st *storagePlan) findUUID(uuid string) (driver.Slot, driver.Medium, bool) {
	return st.find(func(m driver.Medium) bool { return uuid != "" && m.UUID == uuid })
}

// findDisk looks for the device that holds the disk, or an image a snapshot put
// on top of it.
func (st *storagePlan) findDisk(uuid string) (driver.Slot, driver.Medium, bool) {
	return st.find(func(m driver.Medium) bool { return uuid != "" && st.base(m.UUID) == uuid })
}

// base is the disk an image of a snapshot builds on.
func (st *storagePlan) base(uuid string) string {
	for range len(st.hdds) {
		h, ok := st.hdds[uuid]
		if !ok || h.Parent == "" {
			break
		}
		uuid = h.Parent
	}
	return uuid
}

// snapshotted reports whether snapshots depend on the disk.
func (st *storagePlan) snapshotted(uuid string) bool {
	if st.hdds[uuid].Parent != "" {
		return true
	}
	for _, h := range st.hdds {
		if h.Parent == uuid {
			return true
		}
	}
	return false
}

// cloned reports whether the disk is what a linked clone writes to, on a disk of
// its master, and the machine has no snapshots of it. A full copy can take its
// place, which leaves the disk of the master alone.
func (st *storagePlan) cloned(h driver.HDD) bool {
	parent, ok := st.hdds[h.Parent]
	if !ok || len(parent.Machines) == 0 || slices.Contains(parent.Machines, st.s.id()) {
		return false
	}
	for _, other := range st.hdds {
		if other.Parent == h.UUID {
			return false
		}
	}
	return true
}

// shared reports whether another machine holds the disk.
func (st *storagePlan) shared(h driver.HDD) bool {
	return slices.ContainsFunc(h.Machines, func(id string) bool { return id != st.s.id() })
}

// samePath reports whether two paths name one file.
func (st *storagePlan) samePath(a, b string) bool {
	if st.windows {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func (st *storagePlan) registeredAt(path string) (driver.HDD, bool) {
	for _, h := range st.hdds {
		if st.samePath(h.Location, path) {
			return h, true
		}
	}
	return driver.HDD{}, false
}

// taken reports whether something is at the path, or is going to be.
func (st *storagePlan) taken(path string) bool {
	_, registered := st.registeredAt(path)
	return registered || fileExists(path) ||
		slices.ContainsFunc(st.planned, func(p string) bool { return st.samePath(p, path) })
}

// free empties a device for what is planned after.
func (st *storagePlan) free(s driver.Slot) {
	delete(st.used, s)
	st.gone[s] = true
}

func isHardDisk(m driver.Medium) bool {
	return slices.Contains([]string{".vdi", ".vmdk", ".vhd"}, strings.ToLower(filepath.Ext(m.Location)))
}

func baseName(path string) string {
	return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
}

func (st *storagePlan) noControllers() error {
	types := make([]string, 0, len(buses))
	for name := range buses {
		types = append(types, name)
	}
	slices.Sort(types)
	return ErrDiskControllers.With("supported_types", strings.Join(types, ", "))
}

// bootController is the controller with the disk the machine boots from.
func (st *storagePlan) bootController() (driver.Controller, bool) {
	for _, c := range st.supported {
		if slices.ContainsFunc(c.Media, isHardDisk) {
			return c, true
		}
	}
	return driver.Controller{}, false
}

// primary is the disk on the first device of that controller.
func (st *storagePlan) primary() (driver.Slot, driver.Medium, error) {
	c, ok := st.bootController()
	if !ok {
		return driver.Slot{}, driver.Medium{}, st.noControllers()
	}
	for _, m := range c.Media {
		if m.Port == 0 && m.Device == 0 {
			return driver.Slot{Controller: c.Name}, m, nil
		}
	}
	return driver.Slot{}, driver.Medium{}, ErrDiskPrimary
}

func (st *storagePlan) isPrimary(s driver.Slot) bool {
	primary, _, err := st.primary()
	return err == nil && primary == s
}

// take reserves a free device for a disk or a DVD. Disks go where the primary
// disk is, DVDs on the first controller, as in Vagrant.
func (st *storagePlan) take(kind string) (driver.Slot, error) {
	var c driver.Controller
	switch {
	case len(st.supported) == 0:
		return driver.Slot{}, st.noControllers()
	case kind == typeDVD || len(st.supported) == 1:
		c = st.supported[0]
	default:
		var ok bool
		if c, ok = st.bootController(); !ok {
			return driver.Slot{}, st.noControllers()
		}
	}
	devices := buses[c.Type].devices
	for port := range c.Ports {
		for device := range devices {
			if s := (driver.Slot{Controller: c.Name, Port: port, Device: device}); !st.used[s] {
				st.used[s] = true
				return s, nil
			}
		}
	}
	return driver.Slot{}, ErrDiskLimit.With("limit", strconv.Itoa(c.Ports*devices)).With("name", c.Name)
}

// grows compares the configured size with the size of the disk, in MiB.
func grows(w wantedDisk, h driver.HDD) (bool, error) {
	wanted := w.size >> 20
	if wanted < h.CapacityMB {
		return false, ErrDiskShrink.With("name", w.name).
			With("current", strconv.FormatInt(h.CapacityMB, 10)).With("wanted", strconv.FormatInt(wanted, 10))
	}
	return wanted > h.CapacityMB, nil
}

func (st *storagePlan) checkGrowable(w wantedDisk, h driver.HDD) error {
	if st.snapshotted(h.UUID) && !st.cloned(h) {
		return ErrDisk.With("name", w.name).
			With("reason", "it cannot be resized while the machine has snapshots of it; delete them first")
	}
	return nil
}

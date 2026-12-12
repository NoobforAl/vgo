// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package driver

import (
	"context"
	"regexp"
	"strconv"

	"github.com/NoobforAl/vgo/internal/apperr"
)

// ErrNoMediumID means VBoxManage made a disk and did not say which.
var ErrNoMediumID = apperr.New("virtualbox_medium_id",
	"VBoxManage did not report the ID of the disk %{path}.")

// The kinds of medium a device can hold.
const (
	HardDisk = "hdd"
	DVDDrive = "dvddrive"
)

// Slot is one device of a storage controller.
type Slot struct {
	Controller   string
	Port, Device int
}

// ListHDDs returns every hard disk VirtualBox has registered, the images of
// snapshots among them.
func (d *Driver) ListHDDs(ctx context.Context) ([]HDD, error) {
	out, err := d.retry(ctx, "list", "--long", "hdds")
	if err != nil {
		return nil, err
	}
	return parseHDDs(out), nil
}

// DiskInfo reads what the file of a disk says, registered or not.
func (d *Driver) DiskInfo(ctx context.Context, path string) (HDD, error) {
	out, err := d.once(ctx, "showmediuminfo", "disk", path)
	if err != nil {
		return HDD{}, err
	}
	found := parseHDDs(out)
	if len(found) != 1 {
		return HDD{}, ErrNoMediumID.With("path", path)
	}
	return found[0], nil
}

// CreateDisk makes an empty disk that grows as it is used, and returns its ID.
// It is not retried: the file of a first attempt would be in the way.
func (d *Driver) CreateDisk(ctx context.Context, path string, bytes int64, format string) (string, error) {
	return d.medium(ctx, path, "createmedium", "disk", "--filename", path,
		"--sizebyte", strconv.FormatInt(bytes, 10), "--format", format)
}

// CloneDisk copies a disk into a new file and returns the ID of the copy. It is
// not retried, like CreateDisk.
func (d *Driver) CloneDisk(ctx context.Context, disk, path, format string) (string, error) {
	return d.medium(ctx, path, "clonemedium", "disk", disk, path, "--format", format)
}

var mediumID = regexp.MustCompile(`UUID:\s*([0-9a-fA-F-]{36})`)

// medium runs a command that makes a disk and reads the ID it prints.
func (d *Driver) medium(ctx context.Context, path string, args ...string) (string, error) {
	out, err := d.once(ctx, args...)
	if err != nil {
		return "", err
	}
	m := mediumID.FindStringSubmatch(out)
	if m == nil {
		return "", ErrNoMediumID.With("path", path)
	}
	return m[1], nil
}

// ResizeDisk grows a VDI or VHD disk.
func (d *Driver) ResizeDisk(ctx context.Context, disk string, bytes int64) error {
	_, err := d.retry(ctx, "modifymedium", "disk", disk, "--resizebyte", strconv.FormatInt(bytes, 10))
	return err
}

// Attach puts a medium, given by its ID or path, into a device of a machine
// that is off, in place of what the device held.
func (d *Driver) Attach(ctx context.Context, uuid string, s Slot, kind, medium string) error {
	return d.storageAttach(ctx, uuid, s, "--type", kind, "--medium", medium)
}

// Detach takes away what a device holds. The medium and its file stay.
func (d *Driver) Detach(ctx context.Context, uuid string, s Slot) error {
	return d.storageAttach(ctx, uuid, s, "--medium", "none")
}

func (d *Driver) storageAttach(ctx context.Context, uuid string, s Slot, what ...string) error {
	args := []string{
		"storageattach", uuid, "--storagectl", s.Controller,
		"--port", strconv.Itoa(s.Port), "--device", strconv.Itoa(s.Device),
	}
	_, err := d.retry(ctx, append(args, what...)...)
	return err
}

// DeleteDisk unregisters a hard disk and deletes its file. VirtualBox refuses
// while a machine holds it or a snapshot builds on it.
func (d *Driver) DeleteDisk(ctx context.Context, disk string) error {
	_, err := d.retry(ctx, "closemedium", "disk", disk, "--delete")
	return err
}

// ForgetDVD unregisters a disc image. Its file stays.
func (d *Driver) ForgetDVD(ctx context.Context, image string) error {
	_, err := d.retry(ctx, "closemedium", "dvd", image)
	return err
}

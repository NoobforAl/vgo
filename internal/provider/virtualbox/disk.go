// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui"
)

// maxAppliance bounds how much of an appliance description is read.
const maxAppliance = 10 << 20

// envelope is what matters of an OVF file: its files and its disks.
type envelope struct {
	Files []struct {
		Href string `xml:"href,attr"`
	} `xml:"References>File"`
	Disks []struct {
		Capacity string `xml:"capacity,attr"`
		Units    string `xml:"capacityAllocationUnits,attr"`
	} `xml:"DiskSection>Disk"`
}

var powerOfTwo = regexp.MustCompile(`^byte\s*\*\s*2\^([0-9]{1,2})$`)

// capacity reads the size a disk can grow to.
func capacity(value, units string) (uint64, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("the capacity %q is not a number", value)
	}
	units = strings.TrimSpace(units)
	if units == "" || units == "byte" {
		return n, nil
	}
	m := powerOfTwo.FindStringSubmatch(units)
	if m == nil {
		return 0, fmt.Errorf("the unit %q is not known", units)
	}
	shift, err := strconv.ParseUint(m[1], 10, 6)
	if err != nil {
		return 0, fmt.Errorf("the unit %q is not known", units)
	}
	if n > math.MaxUint64>>shift {
		return math.MaxUint64, nil
	}
	return n << shift, nil
}

func add(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}

// diskNeed returns how much the disks of the box take as they come, and how
// much they can grow to. The second is at least the first. The error is for an
// appliance that does not say; the first number then still holds.
func diskNeed(dir string) (now, most uint64, err error) {
	f, err := os.Open(filepath.Join(dir, appliance))
	if err != nil {
		return 0, 0, fmt.Errorf("open the appliance: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	data, err := io.ReadAll(io.LimitReader(f, maxAppliance))
	if err != nil {
		return 0, 0, fmt.Errorf("read the appliance: %w", err)
	}
	var ovf envelope
	if err := xml.Unmarshal(data, &ovf); err != nil {
		return 0, 0, fmt.Errorf("parse the appliance: %w", err)
	}
	for _, file := range ovf.Files {
		// Only a file of the box itself is looked at.
		info, err := os.Stat(filepath.Join(dir, filepath.Base(file.Href)))
		if err != nil {
			continue
		}
		now = add(now, uint64(max(info.Size(), 0)))
	}
	for _, disk := range ovf.Disks {
		size, err := capacity(disk.Capacity, disk.Units)
		if err != nil {
			return now, now, err
		}
		most = add(most, size)
	}
	return now, max(now, most), nil
}

// existing returns the nearest directory of path that is there, which is on
// the same volume.
func existing(path string) string {
	for {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			return path
		}
		path = parent
	}
}

// shortage is a disk that looks too small for what is about to be done.
type shortage struct {
	action     string
	need, free uint64
	path       string
}

// confirmSpace warns of a shortage and asks whether to go on (ADR-028). The
// answer is no unless the user says yes or asked to ignore it.
func confirmSpace(u ui.UI, ignore bool, s shortage) (bool, error) {
	u.Warn(fmt.Sprintf("Warning: not enough free disk space to %s: about %s needed, %s free at %s.",
		s.action, size(s.need), size(s.free), s.path))
	switch {
	case ignore:
		u.Warn("Continuing because of --ignore-disk-space.")
		return true, nil
	case !u.Interactive():
		u.Warn("Free some space, or pass --ignore-disk-space to continue anyway.")
		return false, nil
	}
	answer, err := u.Ask("Continue anyway? [y/N] ")
	if err != nil {
		return false, fmt.Errorf("ask about disk space: %w", err)
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes", nil
}

func size(n uint64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

// checkDiskSpace compares what the machine may take with what is free where
// VirtualBox creates machines, before anything is created.
func (p *provider) checkDiskSpace() action.Step {
	return step("check_disk_space", func(ctx context.Context, r *action.Run, s *session) error {
		s.phase("Checking disk space")
		folder, err := s.d.MachineFolder(ctx)
		if err != nil {
			return err
		}
		now, most, err := diskNeed(s.box.Dir)
		if err != nil {
			s.m.UI().Warn(fmt.Sprintf("Cannot tell how large the disks of the box can grow: %v", err))
		}
		if s.linkedClone() {
			// The master takes what the box does and stays that size. The clone
			// grows beside it.
			if rec, failed := readMaster(s.box.Dir); failed != nil || rec.ID == "" {
				most = add(most, now)
			}
		}
		free, err := p.Platform.DiskFree(existing(folder))
		if err != nil {
			return fmt.Errorf("find the free disk space: %w", err)
		}
		if most <= free {
			return nil
		}
		if most > now {
			s.m.UI().Warn(fmt.Sprintf("The disks of the box take %s now and can grow to %s.", size(now), size(most)))
		}
		ignore, _ := core.IgnoreDiskSpaceKey.Get(r)
		ok, err := confirmSpace(s.m.UI(), ignore, shortage{
			action: "create the machine", need: most, free: free, path: folder,
		})
		if err != nil {
			return err
		}
		if !ok {
			return ErrDiskSpace.With("need", size(most)).With("free", size(free)).With("path", folder)
		}
		return nil
	})
}

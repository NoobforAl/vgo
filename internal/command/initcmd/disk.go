// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package initcmd

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	store "github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/state"
)

const (
	// nearlyFull is the free space below which "init" says the drive is full.
	nearlyFull = 5 << 30
	// maxOVF bounds how much of a box's description is read.
	maxOVF = 16 << 20
)

// checkDisk warns when a machine of the named box could outgrow the free space
// and lets the user choose (ADR-028). A box that is not installed has no known
// size, so only a nearly full drive is reported then.
func checkDisk(ctx context.Context, inv *cli.Invocation, v values, ignore bool) error {
	need, err := boxCapacity(inv, v)
	if err != nil {
		inv.UI.Warn("Warning: the size of the box's disks could not be read: " + err.Error())
	}
	folder := machineFolder(ctx, inv)
	free, err := inv.Platform.DiskFree(existing(folder))
	if err != nil {
		inv.UI.Warn(fmt.Sprintf("Warning: the free disk space at %s could not be checked: %v", folder, err))
		return nil
	}
	if need <= free {
		if free < nearlyFull {
			inv.UI.Warn(fmt.Sprintf("Warning: the drive of %s is nearly full: %s free.", folder, size(free)))
		}
		return nil
	}

	ui := inv.UI
	ui.Warn(fmt.Sprintf("Warning: a machine of box %q may need up to %s, but %s has %s free.\n"+
		"The virtual disk grows as it is used, so it can start now and fill the drive later.",
		v.BoxName, size(need), folder, size(free)))
	refused := store.ErrDiskSpace.With("action", "create the machine").With("need", size(need)).
		With("free", size(free)).With("path", folder)
	switch {
	case ignore:
		ui.Warn("Continuing because of --ignore-disk-space.")
		return nil
	case !ui.Interactive():
		ui.Warn("Free some space, or pass --ignore-disk-space to continue anyway.")
		return refused
	}
	ui.Info("  1) Continue anyway\n  2) Cancel (default)")
	answer, err := project.Ask(ctx, inv.Interrupt, ui, "Choice [2]: ")
	if err != nil {
		return err //nolint:wrapcheck // already a message for the user
	}
	if answer != "1" {
		return refused
	}
	return nil
}

// findBox returns the directory of the installed box, if there is one.
func findBox(inv *cli.Invocation, v values) (string, bool, error) {
	home, err := state.NewHome(inv.Platform)
	if err != nil {
		return "", false, err //nolint:wrapcheck // already names the directory
	}
	if err = home.Check(); err != nil {
		return "", false, err //nolint:wrapcheck // already names the directory
	}
	provider := inv.Platform.Getenv("VAGRANT_DEFAULT_PROVIDER")
	if provider == "" {
		provider = load.DefaultProvider
	}
	boxes := store.New(store.Options{Home: home, Platform: inv.Platform})
	found, ok, err := boxes.Find(store.Query{Name: v.BoxName, Providers: []string{provider}, Version: v.BoxVersion})
	if err != nil || !ok {
		return "", false, err //nolint:wrapcheck // already names the box
	}
	return found.Dir, true, nil
}

// installedBox is findBox for what only helps to choose: a box that cannot be
// looked up is one that is not known.
func installedBox(inv *cli.Invocation, v values) (string, bool) {
	dir, ok, err := findBox(inv, v)
	if err != nil {
		return "", false // checkDisk reports the same trouble
	}
	return dir, ok
}

// boxCapacity returns the size the disks of the installed box can grow to, or 0
// if that is not known.
func boxCapacity(inv *cli.Invocation, v values) (uint64, error) {
	dir, ok, err := findBox(inv, v)
	if err != nil || !ok {
		return 0, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("look for the box description: %w", err)
	}
	var total uint64
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.EqualFold(filepath.Ext(e.Name()), ".ovf") {
			continue
		}
		n, err := ovfCapacity(filepath.Join(dir, e.Name()))
		if err != nil {
			return 0, err
		}
		total = addCapped(total, n)
	}
	return total, nil
}

func addCapped(a, b uint64) uint64 {
	sum, carry := bits.Add64(a, b, 0)
	if carry != 0 {
		return math.MaxUint64
	}
	return sum
}

// ovfCapacity adds up the capacities in the DiskSection of an OVF file.
func ovfCapacity(path string) (total uint64, err error) {
	f, err := os.Open(path) // #nosec G304 -- a file of an installed box
	if err != nil {
		return 0, fmt.Errorf("open the box description: %w", err)
	}
	defer func() { _ = f.Close() }() // reading only
	decoder := xml.NewDecoder(io.LimitReader(f, maxOVF))
	inSection := false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return total, nil
		}
		if err != nil {
			return 0, fmt.Errorf("read the box description %s: %w", path, err)
		}
		switch element := token.(type) {
		case xml.EndElement:
			if element.Name.Local == "DiskSection" {
				inSection = false
			}
		case xml.StartElement:
			switch {
			case element.Name.Local == "DiskSection":
				inSection = true
			case element.Name.Local == "Disk" && inSection:
				total = addCapped(total, diskCapacity(element.Attr))
			}
		}
	}
}

// diskCapacity reads the size of one disk in bytes, or 0 if it is written in a
// way that is not understood.
func diskCapacity(attributes []xml.Attr) uint64 {
	var capacity uint64
	units := "byte"
	for _, a := range attributes {
		switch a.Name.Local {
		case "capacity":
			capacity, _ = strconv.ParseUint(a.Value, 10, 64) // 0 if not a number
		case "capacityAllocationUnits":
			units = strings.ReplaceAll(a.Value, " ", "")
		}
	}
	if units == "byte" {
		return capacity
	}
	exponent, ok := strings.CutPrefix(units, "byte*2^")
	if !ok {
		return 0
	}
	shift, err := strconv.ParseUint(exponent, 10, 6)
	if err != nil {
		return 0
	}
	high, low := bits.Mul64(capacity, 1<<shift)
	if high != 0 {
		return math.MaxUint64
	}
	return low
}

// machineFolder returns where VirtualBox keeps the disks of machines.
func machineFolder(ctx context.Context, inv *cli.Invocation) string {
	if path := findVBoxManage(inv); path != "" {
		result, err := inv.Runner.Run(ctx, process.Command{
			Path: path, Args: []string{"list", "systemproperties"}, Shield: true,
		})
		if err == nil && result.ExitCode == 0 {
			for line := range strings.Lines(string(result.Stdout)) {
				if value, ok := strings.CutPrefix(line, "Default machine folder:"); ok {
					if value = strings.TrimSpace(value); value != "" {
						return value
					}
				}
			}
		}
	}
	// VirtualBox's own default.
	home, err := inv.Platform.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(home, "VirtualBox VMs")
}

// findVBoxManage looks on PATH and, on Windows, where the installer says.
func findVBoxManage(inv *cli.Invocation) string {
	if path, err := inv.Runner.LookPath("VBoxManage"); err == nil {
		return path
	}
	if inv.Platform.OS != "windows" {
		return ""
	}
	for _, name := range []string{"VBOX_INSTALL_PATH", "VBOX_MSI_INSTALL_PATH"} {
		for _, dir := range filepath.SplitList(inv.Platform.Getenv(name)) {
			if dir == "" {
				continue
			}
			path := filepath.Join(dir, "VBoxManage.exe")
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				return path
			}
		}
	}
	return ""
}

// existing returns the nearest directory of path that is there, which is what
// the free space of a folder that is not made yet is asked about.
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

func size(n uint64) string {
	switch {
	case n >= 1<<40:
		return fmt.Sprintf("%.1f TiB", float64(n)/(1<<40))
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
}

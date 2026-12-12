package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// MarkerName is the file that marks a directory as vgo's.
const MarkerName = "vgo-state.json"

// maxLinks bounds how many symlinks resolving one path may follow.
const maxLinks = 40

// Status says what a would-be state directory holds. The zero value is not a
// valid status and is never writable.
type Status int

const (
	// Absent means nothing exists at the path.
	Absent Status = iota + 1
	// Empty is a directory with no entries.
	Empty
	// Owned is a directory carrying vgo's marker file.
	Owned
	// VagrantState is a directory holding Vagrant's state, marker or not.
	VagrantState
	// Foreign is a directory that is not empty and has no marker.
	Foreign
	// NotDirectory means the path, or one of its parents, is not a directory.
	NotDirectory
)

// String describes the status.
func (s Status) String() string {
	switch s {
	case Absent:
		return "absent"
	case Empty:
		return "empty"
	case Owned:
		return "owned by vgo"
	case VagrantState:
		return "Vagrant state"
	case Foreign:
		return "not empty and not marked as vgo's"
	case NotDirectory:
		return "not a directory"
	default:
		return "unknown"
	}
}

// Inspection is what Inspect found.
type Inspection struct {
	// Path is the absolute form of the inspected path.
	Path string
	// Resolved is Path with symlinks followed. Status describes this location.
	Resolved string
	Status   Status
}

// Writable reports whether vgo may write its state there.
func (i Inspection) Writable() bool {
	return i.Status == Absent || i.Status == Empty || i.Status == Owned
}

// Inspect reports what is at dir and whether vgo may use it. It only reads: it
// never creates or changes anything. When it returns an error the directory must
// be treated as not writable.
func Inspect(dir string) (Inspection, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Inspection{}, fmt.Errorf("resolve %q: %w", dir, err)
	}
	in := Inspection{Path: abs, Resolved: abs}
	resolved, err := resolve(abs, new(int))
	if err != nil {
		return in, err
	}
	in.Resolved = resolved
	status, err := classify(resolved)
	if err != nil {
		return in, err
	}
	in.Status = status
	return in, nil
}

// resolve follows every symlink in an absolute path, including links whose
// target does not exist yet. Parts that do not exist are kept as written.
func resolve(path string, links *int) (string, error) {
	parent := filepath.Dir(path)
	if parent == path {
		return path, nil
	}
	parent, err := resolve(parent, links)
	if err != nil {
		return "", err
	}
	full := filepath.Join(parent, filepath.Base(path))
	info, err := os.Lstat(full)
	if missing(err) {
		return full, nil
	}
	if err != nil {
		return "", fmt.Errorf("inspect %q: %w", full, err)
	}
	// Windows reports junctions as irregular files rather than symlinks.
	if info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
		return full, nil
	}
	target, err := os.Readlink(full)
	if err != nil {
		if info.Mode()&fs.ModeSymlink == 0 {
			return full, nil // some other kind of reparse point
		}
		return "", fmt.Errorf("read link %q: %w", full, err)
	}
	*links++
	if *links > maxLinks {
		return "", fmt.Errorf("%s: too many levels of symbolic links", path)
	}
	switch {
	case filepath.IsAbs(target):
		target = filepath.Clean(target)
	case target != "" && os.IsPathSeparator(target[0]):
		target = filepath.Join(filepath.VolumeName(parent), target)
	default:
		target = filepath.Join(parent, target)
	}
	return resolve(target, links)
}

func classify(dir string) (Status, error) {
	info, err := os.Stat(dir)
	if missing(err) {
		return classifyMissing(dir)
	}
	if err != nil {
		return 0, fmt.Errorf("inspect %q: %w", dir, err)
	}
	if !info.IsDir() {
		return NotDirectory, nil
	}
	// setup_version and rgloader/loader.rb are what Vagrant writes into its home
	// and project directories. They win over vgo's marker.
	for _, name := range []string{"setup_version", filepath.Join("rgloader", "loader.rb")} {
		_, statErr := os.Lstat(filepath.Join(dir, name))
		if statErr == nil {
			return VagrantState, nil
		}
		if !missing(statErr) {
			return 0, fmt.Errorf("inspect %q: %w", dir, statErr)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("list %q: %w", dir, err)
	}
	if len(entries) == 0 {
		return Empty, nil
	}
	marker, err := os.Stat(filepath.Join(dir, MarkerName))
	switch {
	case err == nil && marker.Mode().IsRegular():
		return Owned, nil
	case err != nil && !missing(err):
		return 0, fmt.Errorf("inspect %q: %w", dir, err)
	}
	if onlyVagrantfiles(entries) {
		return Empty, nil
	}
	return Foreign, nil
}

// onlyVagrantfiles reports whether a directory holds nothing but configuration
// files. A user writes the one in the home directory by hand, often before vgo
// has ever used it.
func onlyVagrantfiles(entries []os.DirEntry) bool {
	for _, e := range entries {
		switch e.Name() {
		case "Vagrantfile", "Vagrantfile.hcl", "vagrantfile":
			if e.Type().IsRegular() {
				continue
			}
		}
		return false
	}
	return true
}

// classifyMissing tells a directory that can be created from one that cannot
// because a parent is a file.
func classifyMissing(dir string) (Status, error) {
	for p := filepath.Dir(dir); p != filepath.Dir(p); p = filepath.Dir(p) {
		info, err := os.Stat(p)
		if missing(err) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("inspect %q: %w", p, err)
		}
		if !info.IsDir() {
			return NotDirectory, nil
		}
		break
	}
	return Absent, nil
}

// missing reports whether err means there is nothing at the path.
func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

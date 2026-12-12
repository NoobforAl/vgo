// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package box

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// RemoveRequest is what `box remove` was asked to delete.
type RemoveRequest struct {
	Name         string
	Version      string // exact, not a constraint
	Provider     string
	Architecture string // ArchNone means the box without one

	AllVersions      bool
	AllProviders     bool
	AllArchitectures bool
}

// check refuses options that another option would make meaningless.
func (r RemoveRequest) check() error {
	for _, c := range []struct {
		all   bool
		flag  string
		value string
		other string
	}{
		{r.AllVersions, "--all", r.Version, "--box-version"},
		{r.AllVersions, "--all", r.Provider, "--provider"},
		{r.AllVersions, "--all", r.Architecture, "--architecture"},
		{r.AllProviders, "--all-providers", r.Provider, "--provider"},
		{r.AllProviders, "--all-providers", r.Architecture, "--architecture"},
		{r.AllArchitectures, "--all-architectures", r.Architecture, "--architecture"},
	} {
		if c.all && c.value != "" {
			return ErrInvalidOptions.With("reason", c.flag+" cannot be used with "+c.other+".")
		}
	}
	return nil
}

// distinct returns the different values of one field, sorted.
func distinct(boxes []Box, field func(Box) string, compare func(a, b string) int) []string {
	var values []string
	for _, b := range boxes {
		values = append(values, field(b))
	}
	slices.SortFunc(values, compare)
	return slices.Compact(values)
}

func only(boxes []Box, field func(Box) string, value string) []Box {
	return slices.DeleteFunc(slices.Clone(boxes), func(b Box) bool { return field(b) != value })
}

func boxVersion(b Box) string  { return b.Version }
func boxProvider(b Box) string { return b.Provider }
func boxArch(b Box) string     { return b.Architecture }

func bullets(values []string) string { return " * " + strings.Join(values, "\n * ") }

// Select returns the boxes a removal means, or why it is not clear. It removes
// nothing: the caller confirms boxes that are in use and calls Remove.
func (s *Store) Select(r RemoveRequest) ([]Box, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	all, _, err := s.List()
	if err != nil {
		return nil, err
	}
	boxes := only(all, func(b Box) string { return b.Name }, r.Name)
	if len(boxes) == 0 {
		return nil, ErrRemoveNotFound.With("name", r.Name)
	}
	if r.AllVersions {
		return boxes, nil
	}
	versions := distinct(boxes, boxVersion, compareVersions)
	want := r.Version
	if want == "" {
		if len(versions) > 1 {
			return nil, ErrRemoveMultiVersion.With("name", r.Name).With("versions", bullets(versions))
		}
		want = versions[0]
	}
	if !slices.Contains(versions, want) {
		return nil, ErrRemoveVersionNotFound.With("name", r.Name).With("version", want).
			With("versions", bullets(versions))
	}
	boxes = only(boxes, boxVersion, want)
	if r.AllProviders {
		return boxes, nil
	}
	return selectProvider(boxes, r, want)
}

func selectProvider(boxes []Box, r RemoveRequest, ver string) ([]Box, error) {
	providers := distinct(boxes, boxProvider, strings.Compare)
	want := r.Provider
	if want == "" {
		if len(providers) > 1 {
			return nil, ErrRemoveMultiProvider.With("name", r.Name).With("version", ver).
				With("providers", strings.Join(providers, ", "))
		}
		want = providers[0]
	}
	if !slices.Contains(providers, want) {
		return nil, ErrRemoveProviderNotFound.With("name", r.Name).With("version", ver).
			With("provider", want).With("providers", strings.Join(providers, ", "))
	}
	boxes = only(boxes, boxProvider, want)
	if r.AllArchitectures {
		return boxes, nil
	}
	var names []string
	for _, a := range distinct(boxes, boxArch, strings.Compare) {
		if a == "" {
			a = ArchNone
		}
		names = append(names, a)
	}
	if r.Architecture == "" {
		if len(names) > 1 {
			return nil, ErrRemoveMultiArchitecture.With("name", r.Name).With("version", ver).
				With("provider", want).With("architectures", strings.Join(names, ", "))
		}
		return boxes, nil
	}
	if !slices.Contains(names, r.Architecture) {
		return nil, ErrRemoveArchitectureNotFound.With("name", r.Name).With("version", ver).
			With("provider", want).With("architecture", r.Architecture).
			With("architectures", strings.Join(names, ", "))
	}
	if r.Architecture == ArchNone {
		return only(boxes, boxArch, ""), nil
	}
	return only(boxes, boxArch, r.Architecture), nil
}

// Prunable splits the installed boxes into the newest of each name, provider
// and architecture, and the older ones. An empty name or provider matches all.
func (s *Store) Prunable(name, provider string) (keep, old []Box, err error) {
	all, _, err := s.List()
	if err != nil {
		return nil, nil, err
	}
	// List orders the versions of a name and provider from old to new.
	newest := map[[3]string]Box{}
	var matching []Box
	for _, b := range all {
		if (name != "" && b.Name != name) || (provider != "" && b.Provider != provider) {
			continue
		}
		matching = append(matching, b)
		newest[[3]string{b.Name, b.Provider, b.Architecture}] = b
	}
	for _, b := range matching {
		if newest[[3]string{b.Name, b.Provider, b.Architecture}].Version == b.Version {
			keep = append(keep, b)
		} else {
			old = append(old, b)
		}
	}
	return keep, old, nil
}

// boxPath returns where a box of these fields is stored.
func (s *Store) boxPath(b Box) (string, error) {
	name, err := encodeName(s.platform.OS, b.Name)
	if err != nil {
		return "", err
	}
	if !validVersion(b.Version) {
		return "", ErrInvalidName.With("name", b.Version).With("what", "version")
	}
	if err := validPlain("provider", b.Provider); err != nil {
		return "", err
	}
	parts := []string{s.root(), name, b.Version}
	if b.Architecture != "" {
		if err := validPlain("architecture", b.Architecture); err != nil {
			return "", err
		}
		parts = append(parts, b.Architecture)
	}
	return filepath.Join(append(parts, b.Provider)...), nil
}

// Remove deletes one installed box, and the directories that it leaves empty.
func (s *Store) Remove(ctx context.Context, b Box) (err error) {
	dir, err := s.boxPath(b)
	if err != nil {
		return err
	}
	if !isFile(filepath.Join(dir, metadataFile)) {
		return ErrNotFound.With("name", b.Name)
	}
	if _, err = s.home.Ensure(boxesDir); err != nil {
		return fmt.Errorf("remove box %s: %w", b.Name, err)
	}
	lock, err := s.home.Lock(ctx, storeLock)
	if err != nil {
		return fmt.Errorf("remove box %s: %w", b.Name, err)
	}
	defer func() { err = errors.Join(err, lock.Unlock()) }()
	return s.removeLocked(b.Name, dir)
}

// removeLocked deletes the box in dir while the store lock is held. The box
// disappears at once, by a rename, and is deleted after that.
func (s *Store) removeLocked(name, dir string) error {
	trash, err := os.MkdirTemp(s.root(), tempPrefix+nameKey(name)+"-old-*")
	if err != nil {
		return fmt.Errorf("remove box %s: %w", name, err)
	}
	if err := rename(dir, filepath.Join(trash, "box")); err != nil {
		return errors.Join(fmt.Errorf("remove box %s: %w", name, err), os.Remove(trash))
	}
	if err := removeAll(trash); err != nil {
		return fmt.Errorf("delete the files of box %s: %w", name, err)
	}
	return s.clean(name, filepath.Dir(dir))
}

// clean deletes the empty directories above a removed box, and the whole name
// directory once it has no box left.
func (s *Store) clean(name, parent string) error {
	encoded, err := encodeName(s.platform.OS, name)
	if err != nil {
		return err
	}
	nameDir := filepath.Join(s.root(), encoded)
	for ; parent != nameDir && parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
		children, failed := os.ReadDir(parent)
		if errors.Is(failed, fs.ErrNotExist) {
			continue
		}
		if failed != nil {
			return fmt.Errorf("clean up after box %s: %w", name, failed)
		}
		if len(children) > 0 {
			break
		}
		if failed = patiently(func() error { return os.Remove(parent) }); failed != nil {
			return fmt.Errorf("clean up after box %s: %w", name, failed)
		}
	}
	// Only the catalog address may go with the last box: anything else, even a
	// box that cannot be read, may still be somebody's files.
	entries, err := os.ReadDir(nameDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("clean up after box %s: %w", name, err)
	}
	if slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() != metadataURLFile }) {
		return nil
	}
	if err := removeAll(nameDir); err != nil {
		return fmt.Errorf("clean up after box %s: %w", name, err)
	}
	return nil
}

// Windows lets a virus scanner or an indexer hold a file that was just written
// or deleted, which makes renaming or deleting its directory fail for a moment.
const patience = 5 * time.Second

func patiently(op func() error) error {
	deadline := time.Now().Add(patience)
	for wait := time.Millisecond; ; wait = min(2*wait, 100*time.Millisecond) {
		err := op()
		if err == nil || errors.Is(err, fs.ErrNotExist) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(wait)
	}
}

// rename is os.Rename with patience.
func rename(from, to string) error {
	if err := patiently(func() error { return os.Rename(from, to) }); err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	return nil
}

// removeAll is os.RemoveAll with patience.
func removeAll(path string) error {
	if err := patiently(func() error { return os.RemoveAll(path) }); err != nil {
		return fmt.Errorf("delete: %w", err)
	}
	return nil
}

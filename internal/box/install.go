// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package box

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
)

// tempPrefix starts the temporary directories of the store. Each one carries the
// key of the lock that its owner holds, so that leftovers can be told apart.
const tempPrefix = ".tmp-"

// Shortage is a lack of disk space that the user may accept (ADR-028).
type Shortage struct {
	Action string // "download the box" or "unpack the box"
	Need   uint64 // bytes, at least
	Free   uint64
	Path   string
}

func nameKey(name string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(name)))
	return hex.EncodeToString(sum[:8])
}

func addLock(key string) string { return "box-add-" + key }

// lockName lets one add of a box name run at a time, and deletes what adds that
// were killed left behind.
func (s *Store) lockName(ctx context.Context, name string) (*state.Lock, error) {
	if _, err := s.home.Ensure(boxesDir); err != nil {
		return nil, fmt.Errorf("add box %s: %w", name, err)
	}
	key := nameKey(name)
	lock, err := s.home.Lock(ctx, addLock(key))
	if err != nil {
		return nil, fmt.Errorf("add box %s: %w", name, err)
	}
	if err := s.sweep(ctx, key); err != nil {
		return nil, errors.Join(err, lock.Unlock())
	}
	return lock, nil
}

// sweep removes temporary directories whose owner is gone: own is the key of
// the lock the caller holds, and others are tried. Directories of set aside
// boxes are only in use while the store lock is held, so it is taken here.
func (s *Store) sweep(ctx context.Context, own string) (err error) {
	store, err := s.home.Lock(ctx, storeLock)
	if err != nil {
		return fmt.Errorf("clean the box store: %w", err)
	}
	defer func() { err = errors.Join(err, store.Unlock()) }()
	entries, err := os.ReadDir(s.root())
	if err != nil {
		return fmt.Errorf("clean the box store: %w", err)
	}
	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), tempPrefix)
		if !ok || !e.IsDir() {
			continue
		}
		key, _, _ := strings.Cut(rest, "-")
		if key == own {
			err = removeAll(filepath.Join(s.root(), e.Name()))
		} else {
			err = s.sweepOther(key, e.Name())
		}
		if err != nil {
			return fmt.Errorf("remove what an earlier run left in the box store: %w", err)
		}
	}
	return nil
}

func (s *Store) sweepOther(key, dir string) (err error) {
	lock, err := s.home.TryLock(addLock(key))
	if errors.Is(err, state.ErrLocked) {
		return nil // still in use
	}
	if err != nil {
		return fmt.Errorf("lock: %w", err)
	}
	defer func() { err = errors.Join(err, lock.Unlock()) }()
	if err := removeAll(filepath.Join(s.root(), dir)); err != nil {
		return fmt.Errorf("delete: %w", err)
	}
	return nil
}

// checkSpace compares a need with the free space of the store's volume. A lack
// is an error unless confirm accepts it.
func (s *Store) checkSpace(ctx context.Context, action string, need uint64,
	confirm func(context.Context, Shortage) (bool, error),
) error {
	dir := s.root()
	free, err := s.platform.DiskFree(dir)
	if err != nil {
		return fmt.Errorf("find the free disk space: %w", err)
	}
	if need <= free {
		return nil
	}
	if confirm != nil {
		ok, err := confirm(ctx, Shortage{Action: action, Need: need, Free: free, Path: dir})
		if err != nil {
			return fmt.Errorf("ask about disk space: %w", err)
		}
		if ok {
			return nil
		}
	}
	return ErrDiskSpace.With("action", action).With("need", size(need)).With("free", size(free)).With("path", dir)
}

// size writes a number of bytes for people.
func size(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, suffix := float64(n)/unit, 0
	for value >= unit && suffix < 3 {
		value, suffix = value/unit, suffix+1
	}
	return fmt.Sprintf("%.1f %ciB", value, "KMGT"[suffix])
}

// install is one box file on its way into the store.
type install struct {
	archive string
	name    string
	version string
	// providers are the acceptable ones; none accepts what the box says.
	providers []string
	// arch is where to store it. With fromBox it is only the fallback for a
	// box that does not say its own.
	arch    string
	fromBox bool
	// request is the architecture that was asked for.
	request     archSelector
	metadataURL string
	force       bool
	confirm     func(context.Context, Shortage) (bool, error)
}

// existing returns the installed boxes that in would collide with.
func (s *Store) existing(in install, providers []string) ([]Box, error) {
	wanted := []string{in.arch}
	if in.arch == "" {
		wanted = []string{ArchNone}
	}
	if in.request.auto && in.fromBox {
		wanted = append(wanted, ArchAuto)
	}
	var found []Box
	for _, arch := range wanted {
		b, ok, err := s.Find(Query{Name: in.name, Providers: providers, Version: "= " + in.version, Architecture: arch})
		// A damaged box is in the way too, but --force may replace it.
		if err != nil {
			if in.force {
				continue
			}
			return nil, err
		}
		if ok && !slices.Contains(found, b) {
			found = append(found, b)
		}
	}
	return found, nil
}

// refuseExisting fails when the box is installed already and force is not set.
func (s *Store) refuseExisting(in install, providers []string) error {
	if in.force {
		return nil
	}
	found, err := s.existing(in, providers)
	if err != nil || len(found) == 0 {
		return err
	}
	return ErrAlreadyExists.With("name", in.name).With("provider", found[0].Provider).With("version", in.version)
}

// install unpacks a box file and renames it into place. The caller holds the
// lock of the name.
func (s *Store) install(ctx context.Context, in install) (_ Box, err error) {
	p, err := scan(ctx, in.archive)
	if err != nil {
		return Box{}, err
	}
	if p.metadata == nil {
		return Box{}, ErrMetadataFileNotFound.With("name", in.name)
	}
	meta, err := parseBoxMetadata(in.name, p.metadata)
	if err != nil {
		return Box{}, err
	}
	provider, _ := meta["provider"].(string)
	if len(in.providers) > 0 && !slices.Contains(in.providers, provider) {
		return Box{}, ErrProviderDoesntMatch.With("expected", strings.Join(in.providers, ", ")).With("actual", provider)
	}
	if own, ok := meta["architecture"].(string); ok && in.fromBox && own != "" && own != unknownArch {
		in.arch = own
	}
	target := Box{Name: in.name, Version: in.version, Provider: provider, Architecture: in.arch, MetadataURL: in.metadataURL}
	if target.Dir, err = s.boxPath(target); err != nil {
		return Box{}, err
	}
	if err = s.refuseExisting(in, []string{provider}); err != nil {
		return Box{}, err
	}
	if err = s.checkSpace(ctx, "unpack the box", p.total, in.confirm); err != nil {
		return Box{}, err
	}

	staging, err := os.MkdirTemp(s.root(), tempPrefix+nameKey(in.name)+"-*")
	if err != nil {
		return Box{}, fmt.Errorf("unpack box %s: %w", in.name, err)
	}
	// After a successful commit the directory is no longer there.
	defer func() { err = errors.Join(err, removeAll(staging)) }()
	task := s.progress.Start("Unpacking "+in.name, int64(p.total), ui.Bytes) // #nosec G115 -- grow bounds the total
	err = extract(ctx, in.archive, staging, p, task)
	task.Finish(err)
	if err != nil {
		return Box{}, err
	}
	if err = s.commit(ctx, in, staging, target); err != nil {
		return Box{}, err
	}
	if target.MetadataURL == "" {
		if target.MetadataURL, err = readMetadataURL(s.nameDir(target)); err != nil {
			return Box{}, err
		}
	}
	return target, nil
}

// nameDir is the directory of the name of an installed box.
func (s *Store) nameDir(b Box) string {
	dir := filepath.Dir(filepath.Dir(b.Dir))
	if b.Architecture != "" {
		dir = filepath.Dir(dir)
	}
	return dir
}

// commit moves an unpacked box into place while the store lock is held.
func (s *Store) commit(ctx context.Context, in install, staging string, target Box) (err error) {
	lock, err := s.home.Lock(ctx, storeLock)
	if err != nil {
		return fmt.Errorf("add box %s: %w", in.name, err)
	}
	defer func() { err = errors.Join(err, lock.Unlock()) }()

	if err = s.refuseExisting(in, []string{target.Provider}); err != nil {
		return err
	}
	var replaced []Box
	if in.force {
		if replaced, err = s.existing(in, []string{target.Provider}); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(target.Dir), 0o700); err != nil {
		return fmt.Errorf("add box %s: %w", in.name, err)
	}
	if err := s.moveInto(staging, target); err != nil {
		return err
	}
	for _, old := range replaced {
		// The same box under another spelling of its version or architecture.
		if old.Dir == target.Dir || sameDir(old.Dir, target.Dir) {
			continue
		}
		if err := s.removeLocked(in.name, old.Dir); err != nil {
			return err
		}
	}
	if in.metadataURL != "" {
		path := filepath.Join(s.nameDir(target), metadataURLFile)
		if err := state.WriteFileAtomic(path, []byte(in.metadataURL), 0o600); err != nil {
			return fmt.Errorf("add box %s: %w", in.name, err)
		}
	}
	return nil
}

func sameDir(a, b string) bool {
	ai, errA := os.Stat(a)
	bi, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ai, bi)
}

// moveInto renames staging to the directory of the box. A box that is there is
// set aside first, and put back if the rename fails.
func (s *Store) moveInto(staging string, target Box) (err error) {
	trash, err := os.MkdirTemp(s.root(), tempPrefix+nameKey(target.Name)+"-old-*")
	if err != nil {
		return fmt.Errorf("add box %s: %w", target.Name, err)
	}
	defer func() { err = errors.Join(err, removeAll(trash)) }()
	aside := filepath.Join(trash, "box")
	_, statErr := os.Lstat(target.Dir)
	present := statErr == nil
	if present {
		if err := rename(target.Dir, aside); err != nil {
			return fmt.Errorf("replace box %s: %w", target.Name, err)
		}
	}
	if err := rename(staging, target.Dir); err != nil {
		if present {
			err = errors.Join(err, rename(aside, target.Dir))
		}
		return fmt.Errorf("add box %s: %w", target.Name, err)
	}
	return nil
}

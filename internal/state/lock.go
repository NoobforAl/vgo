package state

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
)

// lockPoll is how often a waiting lock tries the file again.
const lockPoll = 50 * time.Millisecond

// slots holds one in-process mutex per lock file. A channel rather than a
// sync.Mutex so that waiting can be cancelled.
var slots = struct {
	sync.Mutex
	m map[string]chan struct{}
}{m: map[string]chan struct{}{}}

// Lock is a held lock. It excludes other goroutines and other processes, and is
// not reentrant. The lock file stays on disk.
type Lock struct {
	file *flock.Flock
	slot chan struct{}
	once sync.Once
}

// Unlock releases the lock. Calls after the first do nothing.
func (l *Lock) Unlock() (err error) {
	l.once.Do(func() {
		if unlockErr := l.file.Unlock(); unlockErr != nil {
			err = fmt.Errorf("unlock %q: %w", l.file.Path(), unlockErr)
		}
		<-l.slot
	})
	return err
}

// Lock waits until it holds the named lock of the home or ctx is done.
func (h *Home) Lock(ctx context.Context, name string) (*Lock, error) {
	path, err := h.lockPath(name)
	if err != nil {
		return nil, err
	}
	return lockFile(ctx, path)
}

// TryLock takes the named lock of the home, or returns ErrLocked at once.
func (h *Home) TryLock(name string) (*Lock, error) {
	path, err := h.lockPath(name)
	if err != nil {
		return nil, err
	}
	return tryLockFile(path)
}

// TryLockMachine takes the lock that guards actions on a machine, or returns
// ErrMachineActionLocked at once. All providers of one machine name share it.
func (h *Home) TryLockMachine(m *Machine, action string) (*Lock, error) {
	dir, err := normalise(m.project.Dir())
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(dir + "\x00" + m.name))
	lock, err := h.TryLock("machine-action-" + hex.EncodeToString(sum[:16]))
	if errors.Is(err, ErrLocked) {
		return nil, ErrMachineActionLocked.With("action", action).With("name", m.name)
	}
	return lock, err
}

func (h *Home) lockPath(name string) (string, error) {
	file := name + ".lock"
	if err := validName(file); err != nil {
		return "", err
	}
	dir, err := h.root.ensure("data", "locks")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, file), nil
}

// normalise makes the different spellings of one path equal. Folding case on a
// case-sensitive volume only makes two locks share more than they need.
func normalise(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %q: %w", path, err)
	}
	resolved, err := resolve(abs, new(int))
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		resolved = strings.ToLower(resolved)
	}
	return resolved, nil
}

func slotFor(path string) (chan struct{}, error) {
	key, err := normalise(path)
	if err != nil {
		return nil, err
	}
	slots.Lock()
	defer slots.Unlock()
	slot, ok := slots.m[key]
	if !ok {
		slot = make(chan struct{}, 1)
		slots.m[key] = slot
	}
	return slot, nil
}

// lockFile waits for the lock on path. The directory must exist.
func lockFile(ctx context.Context, path string) (*Lock, error) {
	slot, err := slotFor(path)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("lock %q: %w", path, err)
	}
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("lock %q: %w", path, ctx.Err())
	}
	file := flock.New(path)
	if _, err := file.TryLockContext(ctx, lockPoll); err != nil {
		<-slot
		return nil, fmt.Errorf("lock %q: %w", path, err)
	}
	return &Lock{file: file, slot: slot}, nil
}

// tryLockFile is lockFile without the wait.
func tryLockFile(path string) (*Lock, error) {
	slot, err := slotFor(path)
	if err != nil {
		return nil, err
	}
	select {
	case slot <- struct{}{}:
	default:
		return nil, ErrLocked.With("path", path)
	}
	file := flock.New(path)
	ok, err := file.TryLock()
	if err != nil {
		<-slot
		return nil, fmt.Errorf("lock %q: %w", path, err)
	}
	if !ok {
		<-slot
		return nil, ErrLocked.With("path", path)
	}
	return &Lock{file: file, slot: slot}, nil
}

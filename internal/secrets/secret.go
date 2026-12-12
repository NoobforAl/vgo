package secrets

import (
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/awnumar/memcall"
	"github.com/awnumar/memguard"
)

// Secret holds sensitive bytes, such as a private key (ADR-026).
//
// While stored they are encrypted in a memguard enclave; Use opens them in
// locked memory and wipes that memory again. Where the system does not let vgo
// lock memory (ulimit -l), they are kept in ordinary memory instead and Locked
// reports false: memguard itself must not be called then, because it panics or
// deadlocks when it cannot lock a page.
//
// This lowers the risk, it does not remove it. See ADR-026 for the limits.
type Secret struct {
	// All fields are guarded by mu, the package lock.
	enclave *memguard.Enclave
	plain   []byte // only where memory cannot be locked
	purged  bool
}

// ErrPurged is returned for a secret that was destroyed or purged.
var ErrPurged = errors.New("the secret has been wiped")

// errNoLock is returned when memory could be locked when a secret was stored
// and cannot be when it is used.
var errNoLock = errors.New("cannot lock memory to open a secret")

var (
	// mu serialises every use of memguard, so that the probe of canLock holds
	// until the memory is taken, and so that Purge never frees a buffer in use.
	mu   sync.Mutex
	live = map[*Secret]struct{}{}
)

// memguard needs, besides the pages of the secret itself, three pages for its
// key and one for a copy of that key while it opens an enclave.
const keyPages = 4

// lockable reports whether size bytes and memguard's key can be locked now. It
// is a variable so that a test can act as a system that refuses.
var lockable = func(size int) bool {
	page := os.Getpagesize()
	pages := (size+page-1)/page + keyPages
	b, err := memcall.Alloc(pages * page)
	if err != nil {
		return false
	}
	ok := memcall.Lock(b) == nil
	if ok {
		ok = memcall.Unlock(b) == nil
	}
	return memcall.Free(b) == nil && ok
}

// NewSecret stores data and wipes the slice it was given.
func NewSecret(data []byte) *Secret {
	mu.Lock()
	defer mu.Unlock()
	s := &Secret{}
	switch {
	case len(data) == 0:
	case lockable(len(data)):
		s.enclave = memguard.NewEnclave(data) // wipes data
	default:
		s.plain = append([]byte(nil), data...)
		clear(data)
	}
	live[s] = struct{}{}
	return s
}

// Locked reports whether the secret is protected by memguard. It is false for a
// secret kept in ordinary memory because memory cannot be locked.
func (s *Secret) Locked() bool {
	mu.Lock()
	defer mu.Unlock()
	return s.plain == nil
}

// Use calls f with the secret and wipes the bytes afterwards. f must not change
// them, keep a reference to them or call into this type: the memory is read-only
// and is gone when f returns.
func (s *Secret) Use(f func([]byte) error) (err error) {
	mu.Lock()
	defer mu.Unlock()
	switch {
	case s.purged:
		return ErrPurged
	case s.plain != nil:
		view := append([]byte(nil), s.plain...)
		defer clear(view)
		return f(view)
	case s.enclave == nil:
		return f(nil)
	}
	if !lockable(s.enclave.Size()) {
		return errNoLock
	}
	buf, err := s.enclave.Open()
	if err != nil {
		return fmt.Errorf("open a secret: %w", err)
	}
	defer buf.Destroy()
	return f(buf.Bytes())
}

// Destroy wipes the secret. It may be called more than once.
func (s *Secret) Destroy() {
	mu.Lock()
	defer mu.Unlock()
	s.wipe()
	delete(live, s)
}

// wipe needs mu.
func (s *Secret) wipe() {
	clear(s.plain)
	s.plain, s.enclave, s.purged = nil, nil, true
}

// Purge wipes every secret and memguard's key. Call it before vgo ends,
// whatever ends it; vgo does not use memguard's signal handler.
func Purge() {
	mu.Lock()
	defer mu.Unlock()
	for s := range live {
		s.wipe()
	}
	clear(live)
	memguard.Purge()
}

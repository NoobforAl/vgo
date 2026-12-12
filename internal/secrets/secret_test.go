package secrets

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// roundTrip stores a value, reads it back twice and destroys it.
func roundTrip(t *testing.T, value []byte) *Secret {
	t.Helper()
	input := bytes.Clone(value)
	s := NewSecret(input)
	if !bytes.Equal(input, make([]byte, len(value))) {
		t.Errorf("the input was not wiped")
	}
	for range 2 {
		var got []byte
		if err := s.Use(func(b []byte) error { got = bytes.Clone(b); return nil }); err != nil {
			t.Fatalf("Use: %v", err)
		}
		if !bytes.Equal(got, value) {
			t.Fatalf("Use gave %d bytes that are not the %d stored", len(got), len(value))
		}
	}
	want := errors.New("from f")
	if err := s.Use(func([]byte) error { return want }); !errors.Is(err, want) {
		t.Errorf("Use returned %v, not the error of f", err)
	}
	return s
}

func TestSecret(t *testing.T) {
	for name, value := range map[string][]byte{
		"empty": {},
		"short": []byte("hunter2"),
		"pages": bytes.Repeat([]byte("k"), 3*os.Getpagesize()+1),
	} {
		t.Run(name, func(t *testing.T) {
			s := roundTrip(t, value)
			s.Destroy()
			s.Destroy()
			if err := s.Use(func([]byte) error { return nil }); !errors.Is(err, ErrPurged) {
				t.Errorf("Use after Destroy: %v", err)
			}
		})
	}
}

func TestWithoutLockedMemory(t *testing.T) {
	saved := lockable
	lockable = func(int) bool { return false }
	defer func() { lockable = saved }()

	s := roundTrip(t, []byte("hunter2"))
	if s.Locked() {
		t.Error("Locked is true although memory cannot be locked")
	}
	kept := s.plain
	s.Destroy()
	if !bytes.Equal(kept, make([]byte, len(kept))) {
		t.Errorf("Destroy left %q in memory", kept)
	}
}

func TestLockLostAfterStoring(t *testing.T) {
	s := NewSecret([]byte("hunter2"))
	defer s.Destroy()
	if !s.Locked() {
		t.Skip("this system does not let the test lock memory")
	}
	saved := lockable
	lockable = func(int) bool { return false }
	defer func() { lockable = saved }()
	if err := s.Use(func([]byte) error { return nil }); !errors.Is(err, errNoLock) {
		t.Errorf("Use: %v, want errNoLock", err)
	}
}

func TestPurge(t *testing.T) {
	a := NewSecret([]byte("first"))
	saved := lockable
	lockable = func(int) bool { return false }
	b := NewSecret([]byte("second"))
	lockable = saved
	kept := b.plain

	Purge()

	for _, s := range []*Secret{a, b} {
		if err := s.Use(func([]byte) error { return nil }); !errors.Is(err, ErrPurged) {
			t.Errorf("Use after Purge: %v", err)
		}
	}
	if !bytes.Equal(kept, make([]byte, len(kept))) {
		t.Errorf("Purge left %q in memory", kept)
	}
	// Secrets made afterwards work.
	roundTrip(t, []byte("third")).Destroy()
}

func TestSecretsFromSeveralGoroutines(t *testing.T) {
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			value := bytes.Repeat([]byte{byte('a' + i)}, 5000)
			s := NewSecret(bytes.Clone(value))
			defer s.Destroy()
			if err := s.Use(func(b []byte) error {
				if !bytes.Equal(b, value) {
					return errors.New("wrong bytes")
				}
				return nil
			}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

const limitEnv = "VGO_TEST_MEMLOCK_CHILD"

// TestLowMemlockLimit runs this test binary again under "ulimit -l", which is
// how a real system refuses to lock memory. It must neither crash nor hang.
func TestLowMemlockLimit(t *testing.T) {
	if os.Getenv(limitEnv) != "" {
		s := roundTrip(t, bytes.Repeat([]byte("k"), 2000))
		t.Logf("locked=%v", s.Locked())
		s.Destroy()
		Purge()
		return
	}
	if runtime.GOOS != "linux" {
		t.Skip("ulimit -l is checked on Linux")
	}
	for _, kib := range []string{"0", "8"} {
		cmd := exec.Command("sh", "-c", "ulimit -l "+kib+` || exit 42; exec "$0" -test.run='^TestLowMemlockLimit$' -test.v -test.timeout=30s`, os.Args[0])
		cmd.Env = append(os.Environ(), limitEnv+"=1")
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 42 {
			continue // the limit of this system is lower already
		}
		if err != nil {
			t.Fatalf("with ulimit -l %s: %v\n%s", kib, err, out)
		}
		t.Logf("ulimit -l %s: %s", kib, out)
		// Root with CAP_IPC_LOCK is not held to the limit.
		if os.Geteuid() != 0 && !strings.Contains(string(out), "locked=false") {
			t.Errorf("with ulimit -l %s the secret claims to be locked:\n%s", kib, out)
		}
	}
}

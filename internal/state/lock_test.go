package state

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// holderEnv makes the test binary hold a lock instead of running the tests.
const holderEnv = "VGO_TEST_LOCK_HOME"

func TestMain(m *testing.M) {
	if dir := os.Getenv(holderEnv); dir != "" {
		if err := holdLock(dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// holdLock takes the "shared" lock and keeps it until stdin closes.
func holdLock(dir string) error {
	h, err := NewHome(env(map[string]string{"VGO_HOME": dir}))
	if err != nil {
		return err
	}
	lock, err := h.TryLock("shared")
	if err != nil {
		return err
	}
	fmt.Println("locked")
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		return err
	}
	return lock.Unlock()
}

func TestLockHeldByAnotherProcess(t *testing.T) {
	dir := filepath.Join(tempDir(t), "home")
	for _, kill := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0])
		cmd.Env = append(os.Environ(), holderEnv+"="+dir)
		cmd.Stderr = os.Stderr
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(stdout).ReadString('\n')
		if line != "locked\n" {
			t.Fatalf("holder said %q, %v", line, err)
		}

		h := newHome(t, dir)
		if _, err := h.TryLock("shared"); !errors.Is(err, ErrLocked) {
			t.Fatalf("TryLock while held: %v", err)
		}
		short, stop := context.WithTimeout(ctx, 200*time.Millisecond)
		_, err = h.Lock(short, "shared")
		stop()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Lock while held: %v", err)
		}

		// A waiter gets the lock once the holder ends, even if it is killed.
		got := make(chan error, 1)
		go func() {
			lock, err := h.Lock(ctx, "shared")
			if err == nil {
				err = lock.Unlock()
			}
			got <- err
		}()
		if kill {
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
		} else if err := stdin.Close(); err != nil {
			t.Fatal(err)
		}
		if err := <-got; err != nil {
			t.Fatalf("Lock after the holder ended: %v", err)
		}
		if err := cmd.Wait(); err != nil && !kill {
			t.Fatal(err)
		}
	}
}

func TestLockExcludesGoroutines(t *testing.T) {
	h := newHome(t, filepath.Join(tempDir(t), "home"))
	count := 0 // unprotected on purpose: the race detector checks the lock
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			for range 10 {
				lock, err := h.Lock(t.Context(), "count")
				if err != nil {
					t.Error(err)
					return
				}
				count++
				if err := lock.Unlock(); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	if count != 200 {
		t.Errorf("count is %d", count)
	}
}

func TestTryLock(t *testing.T) {
	h := newHome(t, filepath.Join(tempDir(t), "home"))
	lock, err := h.TryLock("a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.TryLock("a"); !errors.Is(err, ErrLocked) {
		t.Errorf("second TryLock: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.Lock(ctx, "b"); !errors.Is(err, context.Canceled) {
		t.Errorf("Lock with a done context: %v", err)
	}
	if err := errors.Join(lock.Unlock(), lock.Unlock()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(h.Dir(), "data", "locks", "a.lock")); err != nil {
		t.Errorf("the lock file is gone: %v", err)
	}
	again, err := h.TryLock("a")
	if err != nil {
		t.Fatal(err)
	}
	if err := again.Unlock(); err != nil {
		t.Fatal(err)
	}
}

func TestMachineActionLock(t *testing.T) {
	base := tempDir(t)
	h := newHome(t, filepath.Join(base, "home"))
	project := newProject(t, base)
	web := newMachine(t, project, "web", "docker")

	lock, err := h.TryLockMachine(web, "up")
	if err != nil {
		t.Fatal(err)
	}
	// Another handle on the same machine, through another provider.
	same := newMachine(t, newProject(t, base), "web", "virtualbox")
	_, err = h.TryLockMachine(same, "destroy")
	if !errors.Is(err, ErrMachineActionLocked) {
		t.Errorf("same machine: %v", err)
	} else if want := "An action 'destroy' was attempted on the machine 'web'"; !strings.Contains(err.Error(), want) {
		t.Errorf("message: %v", err)
	}
	other, err := h.TryLockMachine(newMachine(t, project, "db", "docker"), "up")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(other.Unlock(), lock.Unlock()); err != nil {
		t.Fatal(err)
	}
}

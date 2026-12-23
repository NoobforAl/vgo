//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

const linkedClone = `vm {
  box = "vgo-test/alpine"

  provider "virtualbox" {
    linked_clone = true
    memory       = 512
    cpus         = 1
  }
}
`

// masterID returns the ID in the record of the master VM of the test box, or
// "" if there is none.
func masterID(t *testing.T, home string) string {
	t.Helper()
	var found string
	err := filepath.WalkDir(filepath.Join(home, "boxes"), func(path string, _ fs.DirEntry, err error) error {
		if err == nil && filepath.Base(path) == "virtualbox_master.json" {
			found = path
		}
		return err
	})
	if err != nil || found == "" {
		t.Logf("no record of a master VM: %v", err)
		return ""
	}
	data, err := os.ReadFile(found)
	if err != nil {
		t.Error(err)
		return ""
	}
	var record struct{ Name, ID string }
	if err := json.Unmarshal(data, &record); err != nil || !strings.Contains(record.Name, "_vgo_master_") {
		t.Errorf("the record of the master VM is %s: %v", data, err)
		return ""
	}
	return record.ID
}

// Two projects make their machines from one box at the same time, each with its
// own vgo. They share one master, and either can go without the other noticing.
func TestVirtualBoxLinkedClones(t *testing.T) {
	first, vboxmanage := start(t)
	before := machines(t, vboxmanage)
	second := &run{t: t, binary: first.binary, project: filepath.Join(filepath.Dir(first.project), "second"), env: first.env}
	if err := os.Mkdir(second.project, 0o700); err != nil {
		t.Fatal(err)
	}
	both := []*run{first, second}
	for _, r := range both {
		if err := os.WriteFile(filepath.Join(r.project, "Vagrantfile.hcl"), []byte(linkedClone), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	home := filepath.Join(filepath.Dir(first.project), "home")
	t.Cleanup(func() {
		for _, r := range both {
			if _, err := r.vgo("destroy", "--force"); err != nil {
				t.Errorf("clean up: %v", err)
				return // the master is still needed
			}
		}
		// vgo keeps the master, which only this test uses.
		if id := masterID(t, home); id != "" {
			out, err := exec.CommandContext(context.Background(), vboxmanage, "unregistervm", id, "--delete").CombinedOutput()
			if err != nil {
				t.Errorf("remove the master VM: %v\n%s", err, out)
			}
		}
	})
	added := func() int { return (len(machines(t, vboxmanage)) - len(before)) / 2 } // a name and an ID each

	outs, errs := make([]string, 2), make([]error, 2)
	var wg sync.WaitGroup
	for i, r := range both {
		wg.Go(func() { outs[i], errs[i] = r.vgo("up") })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(outs[0]+outs[1], "Preparing master VM"); n != 1 || added() != 3 {
		t.Errorf("%d masters were made and there are %d new machines, want 1 and 3", n, added())
	}
	master := masterID(t, home)
	if running := list(t, vboxmanage, "runningvms"); strings.Contains(running, master) {
		t.Error("the master runs")
	}

	// Each has its own disk.
	first.ok("ssh", "-c", "echo first > /home/vagrant/mine && sync")
	second.ok("ssh", "-c", "echo second > /home/vagrant/mine && sync")
	expect(t, first.ok("ssh", "-c", "cat /home/vagrant/mine"), "first")

	// The other machine boots and reads its disk after this one is gone.
	first.ok("destroy", "--force")
	expect(t, second.ok("ssh", "-c", "cat /home/vagrant/mine"), "second")
	second.ok("halt")
	second.ok("up")
	expect(t, second.ok("ssh", "-c", "cat /home/vagrant/mine && sudo find / -xdev -type f -exec cat {} + > /dev/null && echo whole"), "whole")

	// A new clone uses the same master, and does not see what others wrote.
	out := first.ok("up")
	if strings.Contains(out, "Preparing master VM") || masterID(t, home) != master {
		t.Error("a second master was made")
	}
	expect(t, first.ok("ssh", "-c", "test -e /home/vagrant/mine || echo clean"), "clean")
	second.ok("destroy", "--force")
	expect(t, first.ok("ssh", "-c", "echo still here"), "still here")
	first.ok("destroy", "--force")

	left := slices.DeleteFunc(machines(t, vboxmanage), func(word string) bool { return slices.Contains(before, word) })
	if len(left) != 2 || !strings.Contains(left[0]+left[1], master) {
		t.Errorf("left besides the master: %q", left)
	}
}

func list(t *testing.T, vboxmanage, what string) string {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), vboxmanage, "list", what).Output()
	if err != nil {
		t.Fatalf("list %s: %v", what, err)
	}
	return string(out)
}

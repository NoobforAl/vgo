//go:build integration

package integration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The global index is used from outside the project: suspend --all-global
// saves the machine, and global-status --prune drops an entry whose machine
// was removed behind vgo's back.
func TestVirtualBoxGlobal(t *testing.T) {
	r, vboxmanage := start(t)
	r.ok("up")

	elsewhere := *r
	elsewhere.project = filepath.Join(filepath.Dir(r.project), "elsewhere")
	if err := os.Mkdir(elsewhere.project, 0o700); err != nil {
		t.Fatal(err)
	}
	expect(t, elsewhere.ok("global-status"), "running")
	elsewhere.ok("suspend", "--all-global")
	expect(t, r.ok("status"), "saved")
	expect(t, elsewhere.ok("global-status"), "saved")
	r.ok("resume")
	expect(t, r.ok("ssh", "-c", "echo back"), "back")

	// VirtualBox forgets the machine; vgo still lists it until --prune.
	id := strings.TrimSpace(read(t, filepath.Join(r.project, ".vgo", "machines", "default", "virtualbox", "id")))
	for _, args := range [][]string{{"controlvm", id, "poweroff"}, {"unregistervm", id, "--delete"}} {
		if out, err := exec.CommandContext(context.Background(), vboxmanage, args...).CombinedOutput(); err != nil {
			t.Fatalf("VBoxManage %v: %v\n%s", args, err, out)
		}
	}
	expect(t, elsewhere.ok("global-status"), r.project)
	pruned := elsewhere.ok("global-status", "--prune")
	if strings.Contains(pruned, r.project) {
		t.Errorf("the entry of the removed machine is still listed:\n%s", pruned)
	}
	expect(t, r.ok("status"), "not created")
}

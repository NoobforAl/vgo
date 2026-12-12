//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const packagedBoxName = "vgo-test/packaged"

// A box made of a machine that vgo booted, and so has its own key, brings up a
// machine that answers. Everything that is packaged is a machine of this test.
func TestVirtualBoxPackage(t *testing.T) {
	r, _ := start(t)

	r.ok("up")
	r.ok("ssh", "-c", "echo kept > /home/vagrant/kept")
	out := r.ok("package", "--output", "made.box")
	expect(t, out, "private key")
	expect(t, r.ok("status"), "poweroff")

	// The machine that was packaged still works.
	r.ok("up")
	expect(t, r.ok("ssh", "-c", "cat /home/vagrant/kept"), "kept")
	r.ok("halt")

	// "--base" only reads the machine, which is the one of this test.
	ids, err := filepath.Glob(filepath.Join(r.project, ".*", "machines", "default", "virtualbox", "id"))
	if err != nil || len(ids) != 1 {
		t.Fatalf("find the ID of the machine: %v %v", ids, err)
	}
	id, err := os.ReadFile(ids[0])
	if err != nil {
		t.Fatal(err)
	}
	r.ok("package", "--base", strings.TrimSpace(string(id)), "--output", "base.box")
	expect(t, r.ok("status"), "poweroff")

	r.ok("destroy", "--force")
	r.ok("box", "add", "--name", packagedBoxName, "made.box")
	r.boxVagrantfile(packagedBoxName, "")
	out = r.ok("up")
	expect(t, out, "Importing base box '"+packagedBoxName+"'")
	expect(t, r.ok("ssh", "-c", "cat /home/vagrant/kept"), "kept")
	r.ok("destroy", "--force")
	expect(t, r.ok("status"), "not created")
}

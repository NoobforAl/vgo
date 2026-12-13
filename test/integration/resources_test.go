//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"testing"
)

// hugeProject asks for far more memory than any computer the tests run on has
// free.
const hugeProject = `vm {
  box = "vgo-test/alpine"

  provider "virtualbox" {
    memory = 4000000
    cpus   = 1
  }
}
`

// TestVirtualBoxResourceCheck looks at the real memory of this computer: "init"
// writes a size, and "up" refuses a machine that cannot fit before it is made.
func TestVirtualBoxResourceCheck(t *testing.T) {
	r, _ := start(t)

	written, err := os.ReadFile(filepath.Join(r.project, "Vagrantfile.hcl"))
	if err != nil {
		t.Fatal(err)
	}
	expect(t, string(written), "memory = ")
	expect(t, string(written), "cpus   = ")

	if err := os.WriteFile(filepath.Join(r.project, "Vagrantfile.hcl"), []byte(hugeProject), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := r.vgo("up")
	if err == nil {
		t.Fatal("up started a machine that does not fit")
	}
	expect(t, out, "may not have what this machine needs")
	expect(t, out, "--ignore-resource-check")
	expect(t, r.ok("status"), "not created")
}

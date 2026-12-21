//go:build integration && windows

package integration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const hypervBoxName = "vgo-test/alpine-hyperv"

// hypervVMs returns the names of the Hyper-V machines, sorted. It skips the
// test when Hyper-V cannot be asked, as without administrator rights.
func hypervVMs(t *testing.T) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"$ErrorActionPreference='Stop'; Get-VM | ForEach-Object { $_.Id.Guid }").CombinedOutput()
	if err != nil {
		t.Skipf("Hyper-V cannot be used (it needs administrator rights): %v\n%s", err, out)
	}
	lines := strings.Fields(strings.ReplaceAll(string(out), "\r", ""))
	slices.Sort(lines)
	return lines
}

// startHyperV builds vgo and prepares a project with the Hyper-V test box. The
// machine is destroyed when the test ends, and the list of Hyper-V machines
// must be what it was.
func startHyperV(t *testing.T) *run {
	t.Helper()
	box := os.Getenv("VGO_TEST_HYPERV_BOX")
	if box == "" {
		box = filepath.Join("..", "..", "testboxes", "generic-alpine319-4.3.12", "hyperv-amd64.box")
	}
	box, err := filepath.Abs(box)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(box); err != nil {
		t.Skipf("no Hyper-V test box: %v", err)
	}
	before := hypervVMs(t)

	root := t.TempDir()
	r := &run{t: t, binary: buildBinary(t), project: filepath.Join(root, "vgoit")}
	if err := os.Mkdir(r.project, 0o700); err != nil {
		t.Fatal(err)
	}
	r.env = append(os.Environ(), "VGO_HOME="+filepath.Join(root, "home"), "VAGRANT_LOG=")
	r.ok("box", "add", "--name", hypervBoxName, box)
	r.boxVagrantfile(hypervBoxName, `  config.vm.synced_folder ".", "/vagrant", disabled: true
  config.vm.provider "hyperv" do |h|
    h.memory = 1024
    h.cpus = 1
  end`)
	r.ok("validate")
	expect(t, r.ok("status"), "not created")

	t.Cleanup(func() {
		if out, err := r.vgo("destroy", "--force"); err != nil {
			t.Errorf("clean up: %v\n%s", err, out)
		}
		if after := hypervVMs(t); !slices.Equal(before, after) {
			t.Errorf("the Hyper-V machines changed:\nbefore %v\nafter  %v", before, after)
		}
	})
	return r
}

// TestHyperVLifecycle takes a real Hyper-V machine through its life.
func TestHyperVLifecycle(t *testing.T) {
	r := startHyperV(t)

	r.ok("up", "--provider=hyperv")
	expect(t, r.ok("status"), "running")
	expect(t, r.ok("ssh", "-c", "cat /etc/alpine-release"), "3.19")
	expect(t, r.ok("ssh-config"), "Port ")
	expect(t, r.ok("ssh", "-c", "grep -c . ~/.ssh/authorized_keys"), "1")
	r.ok("provision")

	r.ok("halt")
	expect(t, r.ok("status"), "off")
	r.ok("up")
	expect(t, r.ok("ssh", "-c", "echo again"), "again")

	r.ok("suspend")
	r.ok("resume")
	expect(t, r.ok("ssh", "-c", "echo resumed"), "resumed")

	r.ok("destroy", "--force")
	expect(t, r.ok("status"), "not created")
}

// TestHyperVPlugins uses a provisioner plugin on a Hyper-V machine.
func TestHyperVPlugins(t *testing.T) {
	r := startHyperV(t)
	sdk, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	workshop := &run{t: t, binary: r.binary, project: t.TempDir(), env: r.env}
	workshop.ok("plugin", "create", "vgoit-say", "--type", "provisioner", "--sdk", sdk)
	dir := filepath.Join(workshop.project, "vgoit-say")
	cmd := exec.CommandContext(context.Background(), "go", "mod", "tidy")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, out)
	}
	workshop.ok("plugin", "install", dir)

	// The plugin's settings are written in HCL, as in TestVirtualBoxPlugins.
	if err := os.Remove(filepath.Join(r.project, "Vagrantfile")); err != nil {
		t.Fatal(err)
	}
	hcl := `vm {
  box = "` + hypervBoxName + `"

  synced_folder "." {
    target   = "/vagrant"
    disabled = true
  }

  provision "vgoit-say" {
    message = "made by a plugin"
  }

  provider "hyperv" {
    memory = 1024
    cpus   = 1
  }
}
`
	if err := os.WriteFile(filepath.Join(r.project, "Vagrantfile.hcl"), []byte(hcl), 0o600); err != nil {
		t.Fatal(err)
	}
	expect(t, r.ok("up", "--provider=hyperv"), "made by a plugin")
	expect(t, r.ok("provision"), "made by a plugin")
	r.ok("destroy", "--force")
}

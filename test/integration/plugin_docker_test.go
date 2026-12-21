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

// TestDockerPlugins uses a provisioner plugin on a Docker machine that has
// SSH. A synced folder plugin is refused there (ADR-036), with a clear reason.
func TestDockerPlugins(t *testing.T) {
	requireDocker(t)
	sdk, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	binary := buildBinary(t)
	home := filepath.Join(t.TempDir(), "home")

	files := sshImage(t)
	files["site/index.txt"] = "from the host\n"
	files["Vagrantfile.hcl"] = `vm {
  synced_folder "." {
    target   = "/vagrant"
    disabled = true
  }

  provision "vgoit-say" {
    message = "made by a plugin"
  }

  synced_folder "site" {
    target            = "/srv/site"
    type              = "vgoit-copy"
    vgoit-copy__owner = "root"
  }

  provider "docker" {
    build_dir = "image"
    has_ssh   = true
  }
}
`
	r := dockerProject(t, binary, home, files)

	workshop := &run{t: t, binary: binary, project: t.TempDir(), env: r.env}
	for _, p := range [][2]string{{"vgoit-say", "provisioner"}, {"vgoit-copy", "synced-folder"}} {
		name, kind := p[0], p[1]
		workshop.ok("plugin", "create", name, "--type", kind, "--sdk", sdk)
		dir := filepath.Join(workshop.project, name)
		cmd := exec.CommandContext(context.Background(), "go", "mod", "tidy")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go mod tidy in %s: %v\n%s", name, err, out)
		}
		workshop.ok("plugin", "install", dir)
	}

	out, err := r.vgo("up", "--provider=docker")
	if err == nil {
		t.Fatal("up took a synced folder plugin on Docker")
	}
	expect(t, out, `does not support type "vgoit-copy"`)
	expect(t, r.ok("status"), "not created")

	vagrantfile := filepath.Join(r.project, "Vagrantfile.hcl")
	content := read(t, vagrantfile)
	start := strings.Index(content, `  synced_folder "site" {`)
	end := strings.Index(content, `  provider "docker" {`)
	if err := os.WriteFile(vagrantfile, []byte(content[:start]+content[end:]), 0o600); err != nil {
		t.Fatal(err)
	}
	expect(t, r.ok("up", "--provider=docker"), "made by a plugin")
	expect(t, r.ok("provision"), "made by a plugin")
	r.ok("destroy", "-f")
}

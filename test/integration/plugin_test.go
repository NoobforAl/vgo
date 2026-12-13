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

// pluginProject is the configuration that uses the two plugins. The setting of
// the provisioner is left to the test.
const pluginProject = `vm {
  box = "vgo-test/alpine"

  provision "vgoit-say" {
    %SETTING% = "made by a plugin"
  }

  synced_folder "site" {
    target             = "/srv/site"
    type               = "vgoit-copy"
    vgoit-copy__owner  = "root"
  }
}
`

// TestVirtualBoxPlugins makes one plugin of each kind with "plugin create",
// installs them and uses them on a real machine.
func TestVirtualBoxPlugins(t *testing.T) {
	r, _ := start(t)
	sdk, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}

	// The plugin projects are made outside the Vagrant project.
	workshop := &run{t: t, binary: r.binary, project: t.TempDir(), env: r.env}
	for _, p := range [][2]string{
		{"vgoit-hi", "command"}, {"vgoit-say", "provisioner"}, {"vgoit-copy", "synced-folder"},
	} {
		name, kind := p[0], p[1]
		workshop.ok("plugin", "create", name, "--type", kind, "--sdk", sdk)
		dir := filepath.Join(workshop.project, name)
		for _, args := range [][]string{{"mod", "tidy"}, {"test", "./..."}} {
			cmd := exec.CommandContext(context.Background(), "go", args...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("go %v in %s: %v\n%s", args, name, err, out)
			}
		}
		workshop.ok("plugin", "install", dir)
	}
	listed := r.ok("plugin", "list")
	for _, name := range []string{"vgoit-hi", "vgoit-say", "vgoit-copy"} {
		expect(t, listed, name)
	}

	if err := os.Mkdir(filepath.Join(r.project, "site"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.project, "site", "index.txt"), []byte("from the host\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configure := func(setting string) {
		t.Helper()
		text := strings.ReplaceAll(pluginProject, "%SETTING%", setting)
		if err := os.WriteFile(filepath.Join(r.project, "Vagrantfile.hcl"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// A setting the plugin does not know stops "up" before there is a machine.
	configure("mesage")
	out, err := r.vgo("up")
	if err == nil {
		t.Fatal("up went on with a setting the plugin refuses")
	}
	expect(t, out, `unknown setting "mesage"`)
	expect(t, r.ok("status"), "not created")

	configure("message")
	out = r.ok("up")
	expect(t, out, "made by a plugin")
	expect(t, out, "Copying ")
	expect(t, r.ok("ssh", "-c", "cat /srv/site/index.txt"), "from the host")
	expect(t, r.ok("ssh", "-c", "stat -c owner=%U /srv/site/index.txt"), "owner=root")
	expect(t, r.ok("vgoit-hi", "--greeting", "howdy"), "howdy")

	// The folder is shared again after a restart, over what is there already.
	r.ok("halt")
	expect(t, r.ok("up"), "Copying ")

	r.ok("destroy", "--force")
	workshop.ok("plugin", "uninstall", "vgoit-hi")
	if _, err := r.vgo("vgoit-hi"); err == nil {
		t.Error("the command of the removed plugin still runs")
	}
}

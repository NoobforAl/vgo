//go:build integration

package integration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	providerPlugin = "vgo-agent-vm" // also the start of the names of its containers
	providerImage  = "vgo-agent-provider-sshd"
)

// TestProviderPlugin makes the provider plugin that "vgo plugin create" writes,
// and takes a machine of it, a container with sshd, through its life with the
// real program, in both configuration formats.
func TestProviderPlugin(t *testing.T) {
	requireDocker(t)
	sdk, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	binary := buildBinary(t)
	home := filepath.Join(t.TempDir(), "home")

	files := sshImage(t)
	files["Vagrantfile.hcl"] = `vm {
  provision "shell" {
    inline = "echo provisioned as $(whoami)"
  }
  provider "` + providerPlugin + `" {
    image = "` + providerImage + `"
  }
}
`
	r := dockerProject(t, binary, home, files)
	containers := func() []string {
		return dockerList(t, "ps", "-a", "-q", "--filter", "name=^/"+providerPlugin+"-")
	}
	if left := containers(); len(left) != 0 {
		t.Fatalf("there are containers of an earlier test: %q", left)
	}
	t.Cleanup(func() {
		_, _ = r.vgo("destroy", "-f") // a test that failed half way may have a machine
		for _, c := range containers() {
			t.Errorf("the container %s was left behind", c)
			dockerOut(t, "rm", "-f", "-v", c)
		}
	})
	dockerOut(t, "build", "-q", "-t", providerImage, filepath.Join(r.project, "image"))
	t.Cleanup(func() { dockerOut(t, "image", "rm", "-f", providerImage) })

	workshop := &run{t: t, binary: binary, project: t.TempDir(), env: r.env}
	workshop.ok("plugin", "create", providerPlugin, "--type", "provider", "--sdk", sdk)
	dir := filepath.Join(workshop.project, providerPlugin)
	for _, args := range [][]string{{"mod", "tidy"}, {"test", "./..."}} {
		cmd := exec.CommandContext(context.Background(), "go", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
	}
	expect(t, workshop.ok("plugin", "install", dir), "provider: "+providerPlugin)
	expect(t, workshop.ok("plugin", "list"), "Built-in providers: virtualbox, docker, hyperv, libvirt\n")

	// As with Docker, "validate" has to be told which provider is meant.
	validate := *r
	validate.env = append(slices.Clone(r.env), "VAGRANT_DEFAULT_PROVIDER="+providerPlugin)
	validate.ok("validate")
	expect(t, r.ok("status"), "not created ("+providerPlugin+")")
	// Named by the project, it is the default provider.
	out := r.ok("up")
	expect(t, out, "with '"+providerPlugin+"' provider")
	expect(t, out, "provisioned as root")
	expect(t, r.ok("status"), "running ("+providerPlugin+")")
	expect(t, r.ok("ssh", "-c", "cat /etc/hostname; whoami"), "vagrant")
	expect(t, r.ok("ssh-config"), "HostName 127.0.0.1")
	expect(t, r.ok("provision"), "provisioned as root")
	r.ok("ssh", "-c", "touch /home/vagrant/kept")
	r.ok("halt")
	expect(t, r.ok("status"), "stopped ("+providerPlugin+")")
	r.ok("up")
	r.ok("ssh", "-c", "test -f /home/vagrant/kept")
	expect(t, r.ok("global-status"), providerPlugin)

	if out, err := r.vgo("suspend"); err == nil {
		t.Errorf("suspend went well:\n%s", out)
	}
	// Removed behind the back of vgo, the machine is forgotten.
	dockerOut(t, "rm", "-f", "-v", containers()[0])
	expect(t, r.ok("status"), "not created")

	// The same in a Vagrantfile, and settings that the plugin refuses.
	if err := os.Remove(filepath.Join(r.project, "Vagrantfile.hcl")); err != nil {
		t.Fatal(err)
	}
	write := func(setting string) {
		t.Helper()
		text := "Vagrant.configure(\"2\") do |config|\n  config.vm.provider \"" + providerPlugin +
			"\" do |p|\n    " + setting + "\n  end\nend\n"
		if err := os.WriteFile(filepath.Join(r.project, "Vagrantfile"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`p.imgae = "x"`)
	out, err = r.vgo("up")
	if err == nil {
		t.Error("up took an unknown setting")
	}
	expect(t, out, `unknown setting "imgae"`)
	// Not a valid name, so that Docker does not look for it on the network.
	write(`p.image = "VGO_AGENT_NO_IMAGE"`)
	if out, err = r.vgo("up"); err == nil {
		t.Error("up made a machine of an image that cannot be")
	}
	expect(t, out, "could not create the machine")
	if left := containers(); len(left) != 0 {
		t.Errorf("a refused up left %q", left)
	}
	expect(t, r.ok("status"), "not created")
	write(`p.image = "` + providerImage + `"`)
	r.ok("up", "--provider="+providerPlugin)
	expect(t, r.ok("ssh", "-c", "whoami"), "vagrant")
	r.ok("destroy", "-f")
	if left := containers(); len(left) != 0 {
		t.Errorf("destroy left %q", strings.Join(left, " "))
	}
	expect(t, r.ok("status"), "not created")
}

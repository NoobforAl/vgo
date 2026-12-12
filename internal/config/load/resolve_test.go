package load_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/load"
)

const overrideProject = `Vagrant.configure("2") do |c|
  c.vm.box = "plain"
  c.vm.define "web"

  c.vm.provider "virtualbox" do |vb, override|
    override.vm.box = "for-virtualbox"
  end

  c.vm.provider "docker" do |d, override|
    override.vm.box = "for-docker"
    override.vm.hostname = "container"
  end
end
`

func TestResolveForAnotherProviderReadsNothing(t *testing.T) {
	p := newProject(t)
	p.write("Vagrantfile", overrideProject)
	res := p.mustLoad()
	if err := os.Remove(filepath.Join(p.root, "Vagrantfile")); err != nil {
		t.Fatal(err)
	}

	tests := []struct{ provider, box, hostname string }{
		{"docker", "for-docker", "container"},
		{"virtualbox", "for-virtualbox", ""},
		{"", "plain", ""},
		{"other", "plain", ""},
		{"docker", "for-docker", "container"}, // resolving changes nothing
	}
	for _, tt := range tests {
		env, err := res.Resolve(tt.provider)
		if err != nil {
			t.Fatal(err)
		}
		vm := env.Machines[0].Config.VM
		if vm.Box.V != tt.box || vm.Hostname.V != tt.hostname {
			t.Errorf("%q: box %q, hostname %q", tt.provider, vm.Box.V, vm.Hostname.V)
		}
		if got := strings.Join(vm.ProviderOrder, ","); got != "virtualbox,docker" {
			t.Errorf("%q: providers %q", tt.provider, got)
		}
	}
	if got := res.Env.Machines[0].Config.VM.Box.V; got != "for-virtualbox" {
		t.Errorf("the loaded environment changed: box %q", got)
	}
}

func TestResolveReportsErrorsOfAnOverride(t *testing.T) {
	p := newProject(t)
	p.write("Vagrantfile", `Vagrant.configure("2") do |c|
  c.vm.box = "a"
  c.vm.provider "docker" do |d, override|
    override.vm.box = "b"
  end
  c.vm.provider "docker" do |d, override|
    override.vm.box_version = "1"
  end
end
`)
	res := p.mustLoad()
	env, err := res.Resolve("docker")
	if err != nil {
		t.Fatal(err)
	}
	if vm := env.Machines[0].Config.VM; vm.Box.V != "b" || vm.BoxVersion.V != "1" {
		t.Errorf("box %q, version %q", vm.Box.V, vm.BoxVersion.V)
	}
}

func TestResolveWithoutALoad(t *testing.T) {
	if env, err := new(load.Result).Resolve("docker"); err == nil || env != nil || errors.Is(err, load.ErrInvalidConfig) {
		t.Errorf("got %v, %v", env, err)
	}
}

package load_test

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/state"
)

// install adds a box holding the given Vagrantfile to the home of the project.
func (p *project) install(name, vagrantfile string) {
	p.t.Helper()
	path := filepath.Join(p.t.TempDir(), "test.box")
	f, err := os.Create(path)
	if err != nil {
		p.t.Fatal(err)
	}
	zip := gzip.NewWriter(f)
	archive := tar.NewWriter(zip)
	for file, content := range map[string]string{"metadata.json": `{"provider":"virtualbox"}`, "Vagrantfile": vagrantfile} {
		if err := archive.WriteHeader(&tar.Header{Name: file, Mode: 0o600, Size: int64(len(content))}); err != nil {
			p.t.Fatal(err)
		}
		if _, err := archive.Write([]byte(content)); err != nil {
			p.t.Fatal(err)
		}
	}
	for _, closer := range []interface{ Close() error }{archive, zip, f} {
		if err := closer.Close(); err != nil {
			p.t.Fatal(err)
		}
	}
	host := platform.Platform{
		OS:          "linux",
		Arch:        "amd64",
		LookupEnv:   func(k string) (string, bool) { v, ok := p.env[k]; return v, ok },
		UserHomeDir: func() (string, error) { return filepath.Join(p.root, "user"), nil },
		Getwd:       func() (string, error) { return p.root, nil },
		DiskFree:    func(string) (uint64, error) { return 1 << 40, nil },
	}
	home, err := state.NewHome(host)
	if err != nil {
		p.t.Fatal(err)
	}
	store := box.New(box.Options{Home: home, Platform: host})
	if _, err := store.Add(context.Background(), box.AddRequest{Name: name, Sources: []string{path}}); err != nil {
		p.t.Fatal(err)
	}
}

func TestBoxVagrantfileIsTheLowestLayer(t *testing.T) {
	p := newProject(t)
	p.install("local/base", `Vagrant.configure("2") do |c|
  c.vm.boot_timeout = 1800
  c.vm.post_up_message = "from the box"
  c.vm.synced_folder ".", "/vagrant", disabled: true
  ["vmware_desktop", "vmware_fusion"].each do |name|
    c.vm.provider name do |v|
      v.gui = false
    end
  end
end
`)
	p.write("Vagrantfile", `Vagrant.configure("2") do |c|
  c.vm.box = "local/base"
  c.vm.post_up_message = "from the project"
end
`)
	vm := p.mustLoad().Env.Machines[0].Config.VM
	if vm.BootTimeout.V != 1800 || vm.PostUpMessage.V != "from the project" {
		t.Errorf("boot_timeout %d, message %q", vm.BootTimeout.V, vm.PostUpMessage.V)
	}
	if len(vm.SyncedFolders) != 1 || !vm.SyncedFolders[0].Disabled.V {
		t.Errorf("the box's folder setting is missing: %+v", vm.SyncedFolders)
	}

	p.write("Vagrantfile", `Vagrant.configure("2") do |c|
  c.vm.box = "local/base"
  c.vm.ignore_box_vagrantfile = true
end
`)
	if got := p.mustLoad().Env.Machines[0].Config.VM.BootTimeout.V; got == 1800 {
		t.Error("ignore_box_vagrantfile was not honoured")
	}
}

func TestBrokenBoxVagrantfileIsReported(t *testing.T) {
	p := newProject(t)
	p.install("local/bad", "puts 'hello'\n")
	p.write("Vagrantfile", "Vagrant.configure(\"2\") do |c|\n  c.vm.box = \"local/bad\"\nend\n")
	if _, err := p.load(); err == nil {
		t.Fatal("the box's Vagrantfile was ignored")
	}
}

func TestSomeoneElsesHomeIsNotReadForBoxes(t *testing.T) {
	p := newProject(t)
	// Makes the home a directory vgo does not own.
	p.install("local/base", "Vagrant.configure(\"2\") do |c|\nend\n")
	if err := os.Remove(filepath.Join(p.env["VGO_HOME"], state.MarkerName)); err != nil {
		t.Fatal(err)
	}
	p.write("Vagrantfile", "Vagrant.configure(\"2\") do |c|\n  c.vm.box = \"local/base\"\nend\n")
	res := p.mustLoad()
	if !strings.Contains(res.Warnings.Error(), "boxes are not read") {
		t.Errorf("no warning: %v", res.Warnings)
	}
}

package load_test

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/platform"
)

// project is a temporary project directory with its own home directory.
type project struct {
	t    *testing.T
	root string
	env  map[string]string
	// plugins stands for the installed plugins.
	plugins config.PluginTypes
}

func newProject(t *testing.T) *project {
	t.Helper()
	root := t.TempDir()
	return &project{t: t, root: root, env: map[string]string{"VGO_HOME": filepath.Join(root, "home")}}
}

func (p *project) write(name, content string) {
	p.t.Helper()
	path := filepath.Join(p.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		p.t.Fatal(err)
	}
}

func (p *project) load() (*load.Result, error) {
	return load.Load(platform.Platform{
		OS:          "linux",
		Arch:        "amd64",
		LookupEnv:   func(k string) (string, bool) { v, ok := p.env[k]; return v, ok },
		UserHomeDir: func() (string, error) { return filepath.Join(p.root, "user"), nil },
		Getwd:       func() (string, error) { return p.root, nil },
	}, p.plugins)
}

func (p *project) mustLoad() *load.Result {
	p.t.Helper()
	res, err := p.load()
	if err != nil {
		p.t.Fatal(err)
	}
	if problems := res.Env.Validate(); problems.HasErrors() {
		p.t.Fatal(problems)
	}
	return res
}

const rubyProject = `# -*- mode: ruby -*-
VAGRANTFILE_API_VERSION = "2"
$setup = <<~SCRIPT
  echo ready
SCRIPT

Vagrant.require_version ">= 2.4"

Vagrant.configure(VAGRANTFILE_API_VERSION) do |config|
  config.vm.box = "local/alpine"
  config.vm.boot_timeout = 120
  config.vm.network "forwarded_port", guest: 80, host: 8080
  config.vm.synced_folder ".", "/vagrant", disabled: true
  config.vm.provision "shell", inline: $setup
  config.ssh.username = "alpine"

  config.vm.provider "virtualbox" do |vb|
    vb.memory = 512
    vb.customize ["modifyvm", :id, "--audio", "none"]
  end

  config.vm.define "web", primary: true do |web|
    web.vm.hostname = "web"
  end
  config.vm.define "db", autostart: false do |db|
    db.vm.hostname = "db"
  end
end
`

const hclProject = `
vagrant {
  required_version = ">= 2.4"
}

vm {
  box          = "local/alpine"
  boot_timeout = 120

  network "forwarded_port" {
    guest = 80
    host  = 8080
  }

  synced_folder "." {
    target   = "/vagrant"
    disabled = true
  }

  provision "shell" {
    inline = "echo ready\n"
  }

  provider "virtualbox" {
    memory = 512

    customize {
      command = ["modifyvm", ":id", "--audio", "none"]
    }
  }
}

ssh {
  username = "alpine"
}

machine "web" {
  primary = true

  vm {
    hostname = "web"
  }
}

machine "db" {
  autostart = false

  vm {
    hostname = "db"
  }
}
`

// summary is the part of a resolved project both formats must agree on.
func summary(res *load.Result) string {
	var b strings.Builder
	line := func(parts ...string) { b.WriteString(strings.Join(parts, " ") + "\n") }
	for _, m := range res.Env.Machines {
		vm := m.Config.VM
		line("machine", m.Name, flag("primary", m.Primary), flag("autostart", m.Autostart))
		line("box", vm.Box.V, "hostname", vm.Hostname.V, "user", m.Config.SSH.Username.V)
		if vm.BootTimeout.V != 120 {
			line("wrong boot_timeout")
		}
		for _, n := range vm.Networks {
			line("network", n.Type, n.ID, flag("disabled", n.Disabled.V))
		}
		for _, f := range vm.SyncedFolders {
			line("folder", f.Name, f.GuestPath.V, flag("disabled", f.Disabled.V))
		}
		for _, p := range vm.Provisioners {
			line("provisioner", p.Type)
		}
		for range vm.VirtualBox.Customizations {
			line("customization")
		}
	}
	return b.String()
}

func flag(name string, on bool) string {
	if on {
		return name
	}
	return "not-" + name
}

func TestBothFormatsGiveTheSameMachines(t *testing.T) {
	ruby := newProject(t)
	ruby.write("Vagrantfile", rubyProject)
	hcl := newProject(t)
	hcl.write("Vagrantfile.hcl", hclProject)

	got, want := summary(ruby.mustLoad()), summary(hcl.mustLoad())
	if got != want {
		t.Errorf("Ruby:\n%s\nHCL:\n%s", got, want)
	}
	for _, expected := range []string{
		"machine web primary autostart\n", "machine db not-primary not-autostart\n",
		"box local/alpine hostname web user alpine\n", "folder /vagrant /vagrant disabled\n",
		"provisioner shell\n",
	} {
		if !strings.Contains(got, expected) {
			t.Errorf("missing %q in:\n%s", expected, got)
		}
	}
}

func TestArchitectureExample(t *testing.T) {
	p := newProject(t)
	doc, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "ARCHITECTURE.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(strings.ReplaceAll(string(doc), "\r\n", "\n"), "```hcl\n")
	example, _, closed := strings.Cut(after, "```")
	if !found || !closed {
		t.Fatal("no HCL example in ARCHITECTURE.md")
	}
	p.write("Vagrantfile.hcl", example)
	if n := len(p.mustLoad().Env.Machines); n != 1 {
		t.Errorf("got %d machines, want 1", n)
	}
}

func TestWalksUpAndPrefersHCL(t *testing.T) {
	p := newProject(t)
	p.write("Vagrantfile", rubyProject)
	p.write("Vagrantfile.hcl", hclProject)
	p.write("a/b/keep", "")
	p.env["VAGRANT_CWD"] = filepath.Join("a", "b")

	res := p.mustLoad()
	if res.Root != p.root || filepath.Base(res.ProjectFile) != "Vagrantfile.hcl" {
		t.Errorf("root %q, file %q", res.Root, res.ProjectFile)
	}
	if !strings.Contains(res.Warnings.Error(), "ignoring Vagrantfile") {
		t.Errorf("warnings: %v", res.Warnings)
	}
}

func TestVagrantfileNameVariable(t *testing.T) {
	p := newProject(t)
	p.write("Other", rubyProject)
	p.env["VAGRANT_VAGRANTFILE"] = "Other"
	if got := filepath.Base(p.mustLoad().ProjectFile); got != "Other" {
		t.Errorf("file %q", got)
	}
}

func TestHomeLayerIsBelowTheProject(t *testing.T) {
	p := newProject(t)
	p.write("home/Vagrantfile", `Vagrant.configure("2") do |c|
  c.vm.box = "from-home"
  c.vm.post_up_message = "from-home"
end
`)
	p.write("Vagrantfile", `Vagrant.configure("2") do |c|
  c.vm.box = "from-project"
end
`)
	vm := p.mustLoad().Env.Machines[0].Config.VM
	if vm.Box.V != "from-project" || vm.PostUpMessage.V != "from-home" {
		t.Errorf("box %q, message %q", vm.Box.V, vm.PostUpMessage.V)
	}
}

func TestErrors(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		env   map[string]string
		want  error
		text  string
	}{
		{name: "no project", want: load.ErrNoEnvironment},
		{name: "missing working directory", env: map[string]string{"VAGRANT_CWD": "nope"}, want: load.ErrNoWorkingDirectory},
		{
			name:  "Ruby that would need to run",
			files: map[string]string{"Vagrantfile": "Vagrant.configure(\"2\") do |c|\n  c.vm.box = ENV[\"BOX\"]\nend\n"},
			want:  load.ErrInvalidConfig, text: "Vagrantfile:2",
		},
		{
			name:  "unknown key",
			files: map[string]string{"Vagrantfile.hcl": "vm {\n  box = \"x\"\n  colour = 1\n}\n"},
			want:  load.ErrInvalidConfig, text: "colour",
		},
		{
			name:  "bad HCL",
			files: map[string]string{"Vagrantfile.hcl": "vm {"},
			want:  load.ErrInvalidConfig, text: "Vagrantfile.hcl:1",
		},
		{
			name:  "newer version required",
			files: map[string]string{"Vagrantfile": "Vagrant.require_version \">= 99\"\n"},
			want:  load.ErrInvalidConfig, text: "99",
		},
	}
	for _, tt := range tests {
		p := newProject(t)
		for name, content := range tt.files {
			p.write(name, content)
		}
		maps.Copy(p.env, tt.env)
		_, err := p.load()
		if !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.text) {
			t.Errorf("%s: got %v", tt.name, err)
		}
	}
}

func TestSensitiveValuesSurviveAFailedLoad(t *testing.T) {
	p := newProject(t)
	p.write("Vagrantfile", `Vagrant.configure("2") do |c|
  c.vagrant.sensitive = ["hunter2"]
  c.vm.colour = "hunter2"
end
`)
	res, err := p.load()
	if !errors.Is(err, load.ErrInvalidConfig) {
		t.Fatalf("got %v", err)
	}
	if res == nil || len(res.Sensitive) != 1 || res.Sensitive[0] != "hunter2" {
		t.Errorf("sensitive values lost: %+v", res)
	}
}

func TestBoxTemplateInclude(t *testing.T) {
	p := newProject(t)
	p.write("Vagrantfile", `Vagrant::Config.run do |config|
  # This Vagrantfile is auto-generated by `+"`vagrant package`"+` to contain
  # the MAC address of the box. Custom configuration should be placed in
  # the actual `+"`Vagrantfile`"+` in this box.
  config.vm.base_mac = "080027AAAAAA"
end

# Load include vagrant file if it exists after the auto-generated
# so it can override any of the settings
include_vagrantfile = File.expand_path("../include/_Vagrantfile", __FILE__)
load include_vagrantfile if File.exist?(include_vagrantfile)
`)
	p.write("include/_Vagrantfile", "Vagrant.configure(\"2\") do |c|\n  c.vm.box = \"included\"\nend\n")
	vm := p.mustLoad().Env.Machines[0].Config.VM
	if vm.BaseMAC.V != "080027AAAAAA" || vm.Box.V != "included" {
		t.Errorf("base_mac %q, box %q", vm.BaseMAC.V, vm.Box.V)
	}
}

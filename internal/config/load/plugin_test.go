package load_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config"
)

func TestLoadPluginTypes(t *testing.T) {
	plugins := config.PluginTypes{Provisioners: []string{"greet"}, SyncedFolders: []string{"myfs"}}
	want := map[string]any{
		"text": "hi", "times": int64(3), "ratio": 1.5, "on": true, "none": nil, "mode": "fast",
		"list": []any{"a", int64(1)}, "table": map[string]any{"k": "v"},
		"nested": map[string]any{"a": int64(1), "b": int64(2)},
	}
	for _, tt := range []struct{ name, file, content string }{
		{"ruby", "Vagrantfile", `Vagrant.configure("2") do |config|
  config.vm.box = "b"
  config.vm.provision "hello", type: "greet", text: "hi", times: 3, ratio: 1.5, run: "always" do |g|
    g.on = true
    g.none = nil
    g.mode = :fast
    g.list = ["a", 1]
    g.table = { "k" => "v" }
    g.nested.a = 1
    g.nested.b = 2
  end
  config.vm.synced_folder ".", "/data", type: "myfs", myfs__level: 2
end
`},
		{"hcl", "Vagrantfile.hcl", `vm {
  box = "b"
  provision "greet" "hello" {
    text  = "hi"
    times = 3
    ratio = 1.5
    run   = "always"
    on    = true
    none  = null
    mode  = "fast"
    list  = ["a", 1]
    table = { k = "v" }
    nested {
      a = 1
    }
    nested {
      b = 2
    }
  }
  synced_folder "." {
    target      = "/data"
    type        = "myfs"
    myfs__level = 2
  }
}
`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			p.write(tt.file, tt.content)
			if _, err := p.load(); err == nil || !strings.Contains(err.Error(), "unknown provisioner type") {
				t.Errorf("without the plugin: %v", err)
			}
			p.plugins = plugins
			res := p.mustLoad()
			if len(res.Warnings) != 0 {
				t.Errorf("warnings: %v", res.Warnings)
			}
			vm := &res.Env.Machines[0].Config.VM
			pr := vm.Provisioners[0]
			if pr.Name != "hello" || pr.Type != "greet" || !pr.Plugin || pr.Run.V != "always" {
				t.Errorf("provisioner: %+v", pr)
			}
			if !reflect.DeepEqual(pr.Settings, want) {
				t.Errorf("settings:\n%#v\nwant:\n%#v", pr.Settings, want)
			}
			f := vm.SyncedFolders[0]
			if !f.Plugin || !reflect.DeepEqual(f.PluginSettings("myfs"), map[string]any{"level": int64(2)}) {
				t.Errorf("folder: %+v", f)
			}
			// Another pass, with the overrides of a provider, accepts them too.
			if _, err := res.Resolve("docker"); err != nil {
				t.Errorf("Resolve: %v", err)
			}
		})
	}
}

func TestLoadPluginProvider(t *testing.T) {
	want := map[string]any{"image": "a", "limits": map[string]any{"cpus": int64(2)}, "ratio": 1.5, "tags": []any{"x"}}
	for _, tt := range []struct{ name, file, content string }{
		{"ruby", "Vagrantfile", `Vagrant.configure("2") do |config|
  config.vm.provider "myvm" do |p, override|
    p.image = "a"
    p.ratio = 1.5
    p.limits.cpus = 2
    p.tags = ["x"]
    override.vm.hostname = "web"
  end
end
`},
		{"hcl", "Vagrantfile.hcl", `vm {
  provider "myvm" {
    image = "a"
    ratio = 1.5
    tags  = ["x"]
    limits {
      cpus = 2
    }
    override {
      vm {
        hostname = "web"
      }
    }
  }
}
`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			p.write(tt.file, tt.content)
			p.plugins = config.PluginTypes{Providers: []config.PluginProvider{{Name: "myvm"}}}
			res, err := p.load()
			if err != nil {
				t.Fatal(err)
			}
			env, err := res.Resolve("myvm")
			if err != nil {
				t.Fatal(err)
			}
			vm := &env.Machines[0].Config.VM
			if !reflect.DeepEqual(vm.ProviderSettings, want) || vm.Hostname.V != "web" || !slices.Equal(vm.ProviderOrder, []string{"myvm"}) {
				t.Errorf("settings %#v, hostname %q, order %q", vm.ProviderSettings, vm.Hostname.V, vm.ProviderOrder)
			}
			if len(env.Warnings) != 0 {
				t.Errorf("warnings %v", env.Warnings)
			}
		})
	}
}

func TestPluginProviderTakesSettingsOnly(t *testing.T) {
	p := newProject(t)
	p.write("Vagrantfile", "Vagrant.configure(\"2\") do |config|\n  config.vm.provider \"myvm\" do |p|\n    p.customize [\"x\"]\n  end\nend\n")
	p.plugins = config.PluginTypes{Providers: []config.PluginProvider{{Name: "myvm"}}}
	if _, err := p.load(); err == nil || !strings.Contains(err.Error(), "settings only") {
		t.Errorf("got %v", err)
	}
}

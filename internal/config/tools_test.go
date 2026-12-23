package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/hclfile"
	"github.com/NoobforAl/vgo/internal/config/source"
)

// toolProject makes a directory with files and returns options for it.
func toolProject(t *testing.T, files ...string) Options {
	t.Helper()
	dir := t.TempDir()
	for _, name := range files {
		at := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(at), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	opts := vbox()
	opts.Root = dir
	return opts
}

func rubyIn(t *testing.T, opts Options, lines ...string) (*Environment, error) {
	t.Helper()
	return validated(Resolve([]Layer{rubyLayer(t, Layer{Name: LayerProject}, lines...)}, opts))
}

func hclIn(t *testing.T, opts Options, text string) (*Environment, error) {
	t.Helper()
	f, err := hclfile.Parse("Vagrantfile.hcl", []byte("vm {\n  box = \"b\"\n"+text+"\n}\n"))
	if err != nil {
		t.Fatal(err)
	}
	return validated(Resolve([]Layer{{Name: LayerProject, File: f}}, opts))
}

// guestFolder finds the synced folder that a provisioner added.
func guestFolder(t *testing.T, env *Environment, guest string) *SyncedFolder {
	t.Helper()
	for _, f := range env.Machines[0].Config.VM.SyncedFolders {
		if f.GuestPath.V == guest {
			return f
		}
	}
	t.Errorf("no synced folder for %q", guest)
	return &SyncedFolder{}
}

func TestChefSettings(t *testing.T) {
	opts := toolProject(t, "cookbooks/a/recipe.rb", "roles/r.json", "site/b/recipe.rb")
	check := func(format string, env *Environment, err error) {
		t.Helper()
		c := provisionsOf(t, env, err)[0].Chef
		if !slices.Equal(c.RunList.V, []string{"recipe[a]", "role[web]", "recipe[b::x]"}) {
			t.Errorf("%s run_list: %q", format, c.RunList.V)
		}
		if c.Product.V != "cinc" || c.OmnibusURL.V != "https://omnitruck.cinc.sh" || c.Version.V != "19" ||
			c.Install.V != InstallForce || c.Attempts.V != 3 || c.LogLevel.V != "debug" ||
			!slices.Equal(c.Arguments.V, []string{"--why-run", "-L", "/a b"}) ||
			!reflect.DeepEqual(c.BinaryEnv.V, []EnvVar{{"A", "1"}, {"B", "x y"}}) {
			t.Errorf("%s: %+v", format, c)
		}
		if want := map[string]any{"n": map[string]any{"port": int64(80)}}; !reflect.DeepEqual(c.JSON.V, want) {
			t.Errorf("%s json: %#v", format, c.JSON.V)
		}
		books := c.CookbooksPath.V
		if len(books) != 3 || books[0].Missing || books[1].Missing || books[2].Guest != "/srv/books" || !books[2].InGuest {
			t.Fatalf("%s cookbooks_path: %+v", format, books)
		}
		for i, name := range []string{"cookbooks", "site"} {
			f := guestFolder(t, env, books[i].Guest)
			if !strings.HasPrefix(books[i].Guest, "/tmp/vagrant-chef/") || !strings.HasSuffix(f.HostPath.V, name) ||
				f.Type.V != "rsync" {
				t.Errorf("%s folder %d: %+v", format, i, f)
			}
		}
		if books[0].Guest == books[1].Guest {
			t.Errorf("%s: two directories at %q", format, books[0].Guest)
		}
		guestFolder(t, env, c.RolesPath.V[0].Guest)
	}
	env, err := rubyIn(t, opts,
		`config.vm.provision "chef_solo" do |chef|`,
		`  chef.add_recipe "a"`,
		`  chef.add_role "web"`,
		`  chef.add_recipe "recipe[b::x]"`,
		`  chef.product = "cinc"`, `  chef.version = "19"`, `  chef.install = :force`, `  chef.attempts = 3`,
		`  chef.log_level = :debug`, `  chef.arguments = "--why-run -L '/a b'"`, `  chef.binary_env = "A=1 B='x y'"`,
		`  chef.json = { "n" => { "port" => 80 } }`,
		`  chef.cookbooks_path = ["cookbooks", "site", [:vm, "/srv/books"]]`,
		`  chef.roles_path = "roles"`, `  chef.synced_folder_type = "rsync"`,
		`end`)
	check("ruby", env, err)
	env, err = hclIn(t, opts, `
  provision "chef_solo" {
    run_list = ["recipe[a]", "role[web]", "recipe[b::x]"]
    product = "cinc"
    version = "19"
    install = "force"
    attempts = 3
    log_level = "debug"
    arguments = ["--why-run", "-L", "/a b"]
    binary_env = "A=1 B='x y'"
    json = { n = { port = 80 } }
    cookbooks_path = ["cookbooks", "site", ["vm", "/srv/books"]]
    roles_path = "roles"
    synced_folder_type = "rsync"
  }`)
	check("hcl", env, err)
}

func TestChefDefaults(t *testing.T) {
	env, err := rubyIn(t, toolProject(t),
		`config.vm.provision "chef_solo"`,
		`config.vm.provision "chef_apply", recipe: "package 'x'"`)
	all := provisionsOf(t, env, err)
	c := all[0].Chef
	if c.Product.V != "chef" || c.Install.V != InstallMissing || c.Version.V != "latest" || c.Channel.V != "stable" ||
		c.OmnibusURL.V != "https://omnitruck.chef.io" || c.Attempts.V != 1 || c.LogLevel.V != "info" ||
		c.ProvisioningPath.V != "/tmp/vagrant-chef" || !c.EnableReporting.V {
		t.Errorf("chef_solo: %+v", c)
	}
	// Vagrant looks for cookbooks here and in the machine.
	if b := c.CookbooksPath.V; len(b) != 2 || !b[0].Missing || b[1].Guest != "/tmp/vagrant-chef/cookbooks" {
		t.Errorf("cookbooks_path: %+v", b)
	}
	if all[1].Chef.UploadPath.V != "/tmp/vagrant-chef-apply" {
		t.Errorf("chef_apply: %+v", all[1].Chef)
	}
}

func TestToolLayers(t *testing.T) {
	opts := toolProject(t, "nodes/n")
	low := rubyLayer(t, Layer{Name: LayerHome}, `config.vm.provision "c", type: "chef_zero" do |c|`,
		`  c.add_recipe "low"`, `  c.json = { "a" => 1, "b" => 1 }`, `  c.nodes_path = "nodes"`, `  c.version = "1"`, `end`)
	high := rubyLayer(t, Layer{Name: LayerProject}, `config.vm.provision "c", type: "chef_zero" do |c|`,
		`  c.add_recipe "high"`, `  c.json = { "b" => 2 }`, `  c.version = "2"`, `end`)
	low.File.Path = "home/Vagrantfile" // the same path would count as one file
	env, err := validated(Resolve([]Layer{low, high}, opts))
	all := provisionsOf(t, env, err)
	c := all[0].Chef
	if len(all) != 1 || !slices.Equal(c.RunList.V, []string{"recipe[low]", "recipe[high]"}) || c.Version.V != "2" ||
		!reflect.DeepEqual(c.JSON.V, map[string]any{"a": int64(1), "b": int64(2)}) || len(c.NodesPath.V) != 1 {
		t.Errorf("merged: %+v", c)
	}
}

func TestPuppetSettings(t *testing.T) {
	opts := toolProject(t, "manifests/default.pp", "envs/test/x", "mods/m/x", "hiera.yaml")
	env, err := rubyIn(t, opts, `config.vm.provision "puppet"`)
	p := provisionsOf(t, env, err)[0].Puppet
	if p.ManifestFile.V != "default.pp" || p.TempDir.V != "/tmp/vagrant-puppet" || p.EnvironmentPath.State == Set {
		t.Errorf("defaults: %+v", p)
	}
	guestFolder(t, env, p.ManifestsPath.V.Guest)

	check := func(format string, env *Environment, err error) {
		t.Helper()
		p := provisionsOf(t, env, err)[0].Puppet
		if p.ManifestFile.State == Set || p.Environment.V != "test" || p.EnvironmentPath.V.Guest != "/t/environments" ||
			!slices.Equal(p.Options.V, []string{"--verbose", "--noop"}) || p.HieraConfigPath.V != "hiera.yaml" ||
			!reflect.DeepEqual(p.Facter.V, map[string]any{"role": "web"}) ||
			!reflect.DeepEqual(p.EnvironmentVariables.V, []EnvVar{{"X", "a b"}}) {
			t.Errorf("%s: %+v", format, p)
		}
		guestFolder(t, env, "/t/environments")
		guestFolder(t, env, p.ModulePath.V[0].Guest)
	}
	env, err = rubyIn(t, opts, `config.vm.provision "puppet" do |p|`,
		`  p.environment_path = "envs"`, `  p.environment = "test"`, `  p.module_path = "mods"`, `  p.temp_dir = "/t"`,
		`  p.options = "--verbose --noop"`, `  p.hiera_config_path = "hiera.yaml"`, `  p.facter = { "role" => "web" }`,
		`  p.environment_variables = { "X" => "a b" }`, `end`)
	check("ruby", env, err)
	env, err = hclIn(t, opts, `
  provision "puppet" {
    environment_path = "envs"
    environment = "test"
    module_path = "mods"
    temp_dir = "/t"
    options = ["--verbose", "--noop"]
    hiera_config_path = "hiera.yaml"
    facter = { role = "web" }
    environment_variables = { X = "a b" }
  }`)
	check("hcl", env, err)
}

func TestSaltSettings(t *testing.T) {
	opts := toolProject(t, "salt/minion", "salt/key/minion.key", "salt/key/minion.pub", "salt/master")
	check := func(format string, env *Environment, err error) {
		t.Helper()
		s := provisionsOf(t, env, err)[0].Salt
		want := map[string]any{"a": map[string]any{"x": int64(1), "y": int64(2)}}
		if !reflect.DeepEqual(s.Pillar.V, want) || !s.Masterless.V || !s.RunHighstate.V || s.MinionID.V != "m1" ||
			!slices.Equal(s.InstallType.V, []string{"stable"}) || s.Version.V != "3007.1" ||
			!slices.Equal(s.CallArgs.V, []string{"test=True"}) {
			t.Errorf("%s: %+v", format, s)
		}
		// The files of the project that Vagrant takes unasked; a master's need a master.
		if s.MinionConfig.V != "salt/minion" || s.MinionKey.V != "salt/key/minion.key" || s.MasterConfig.State == Set {
			t.Errorf("%s files: %+v", format, s)
		}
	}
	env, err := rubyIn(t, opts, `config.vm.provision "salt" do |s|`,
		`  s.masterless = true`, `  s.run_highstate = true`, `  s.minion_id = "m1"`, `  s.install_type = "stable"`,
		`  s.version = "3007.1"`, `  s.salt_call_args = ["test=True"]`,
		`  s.pillar({ "a" => { "x" => 1 } })`, `  s.pillar({ "a" => { "y" => 2 } })`, `end`)
	check("ruby", env, err)
	env, err = hclIn(t, opts, `
  provision "salt" {
    masterless = true
    run_highstate = true
    minion_id = "m1"
    install_type = "stable"
    version = "3007.1"
    salt_call_args = ["test=True"]
    pillar = { a = { x = 1, y = 2 } }
  }`)
	check("hcl", env, err)
}

func TestCFEngineSettings(t *testing.T) {
	opts := toolProject(t, "policy/masterfiles/x", "t.cf")
	check := func(format string, env *Environment, err error) {
		t.Helper()
		c := provisionsOf(t, env, err)[0].CFEngine
		if !c.AmPolicyHub.V || !slices.Equal(c.Classes.V, []string{"a", "b"}) || c.FilesPath.V != "policy" ||
			c.RunFile.V != "t.cf" || !slices.Equal(c.ExtraAgentArgs.V, []string{"-v"}) || c.Install.V != InstallNever ||
			c.PackageName.V != "cfengine-community" || c.Mode.V != "bootstrap" ||
			!strings.HasPrefix(c.DebRepoLine.V, "deb https://") {
			t.Errorf("%s: %+v", format, c)
		}
	}
	env, err := rubyIn(t, opts, `config.vm.provision "cfengine", am_policy_hub: true, classes: ["a", "b"],`,
		`  files_path: "policy", run_file: "t.cf", extra_agent_args: "-v", install: false`)
	check("ruby", env, err)
	env, err = hclIn(t, opts, `
  provision "cfengine" {
    am_policy_hub = true
    classes = ["a", "b"]
    files_path = "policy"
    run_file = "t.cf"
    extra_agent_args = ["-v"]
    install = false
  }`)
	check("hcl", env, err)
}

func TestToolErrors(t *testing.T) {
	opts := toolProject(t, "manifests/default.pp", "key", "dir/x", "envs/test/x")
	const client = `config.vm.provision "chef_client", chef_server_url: "https://c/", validation_key_path: "key"`
	for _, tt := range []struct{ line, want string }{
		{`config.vm.provision "container"`, `use "docker" or "podman"`},

		{`config.vm.provision "chef_solo", colour: 1`, `unknown key "colour" in chef_solo`},
		{`config.vm.provision "chef_solo", chef_server_url: "https://c/"`, `unknown key "chef_server_url"`},
		{`config.vm.provision "chef_solo", product: "chefdk"`, "cannot install the product"},
		{`config.vm.provision "chef_solo", log_level: "loud"`, "expected one of auto"},
		{`config.vm.provision "chef_solo", version: "1; rm"`, "not a version"},
		{`config.vm.provision "chef_solo", channel: "a b"`, "a word of letters"},
		{`config.vm.provision "chef_solo", arguments: "$(x)"`, "shell syntax"},
		{`config.vm.provision "chef_solo", binary_env: "A;b=1"`, "shell syntax"},
		{`config.vm.provision "chef_solo", binary_env: "A-b=1"`, "NAME=value"},
		{`config.vm.provision "chef_solo", attempts: 0`, "1 or more"},
		{`config.vm.provision "chef_solo", run_list: ["recipe[a"]`, "is not"},
		{`config.vm.provision "chef_solo", environment: "e"`, "needs environments_path"},
		{`config.vm.provision "chef_solo", environments_path: "gone"`, `"gone" does not exist`},
		{`config.vm.provision "chef_solo", environments_path: ["dir", "envs"]`, "takes one directory"},
		{`config.vm.provision "chef_solo", custom_config_path: "gone"`, `the file "gone" does not exist`},
		{`config.vm.provision "chef_solo", provisioning_path: "rel"`, "starts with /"},
		{`config.vm.provision "chef_solo", omnibus_url: "file:///x"`, "http or https"},
		{`config.vm.provision "chef_zero"`, "nodes_path is required"},
		{`config.vm.provision "chef_zero", nodes_path: "gone"`, `"gone" does not exist`},
		{`config.vm.provision "chef_client"`, "chef_server_url is required"},
		{`config.vm.provision "chef_client", chef_server_url: "https://c/"`, "validation_key_path is required"},
		{client + `, delete_node: true`, "delete_node is not implemented yet"},
		{client + `, delete_client: true`, "delete_client is not implemented yet"},
		{`config.vm.provision "chef_apply"`, "recipe is required"},
		{`config.vm.provision "chef_apply", recipe: "x", run_list: ["a"]`, `unknown key "run_list"`},

		{`config.vm.provision "puppet", manifest_file: "gone.pp"`, "gone.pp"},
		{`config.vm.provision "puppet", manifests_path: "gone"`, `"gone" does not exist`},
		{`config.vm.provision "puppet", manifests_path: ["vm", "rel"]`, "starts with /"},
		{`config.vm.provision "puppet", module_path: "gone"`, `"gone" does not exist`},
		{`config.vm.provision "puppet", environment: "test"`, "needs environment_path"},
		{`config.vm.provision "puppet", environment_path: "envs"`, `"production" does not exist`},
		{`config.vm.provision "puppet", environment_path: "envs", environment: "../x"`, "letters, digits and _"},
		{`config.vm.provision "puppet", environment_path: "envs", environment: "test", manifests_path: "manifests"`, "needs manifest_file"},
		{`config.vm.provision "puppet", facter: { "a b" => 1 }`, "cannot be the name of a fact"},
		{`config.vm.provision "puppet", facter: { "a" => [1] }`, "needs structured_facts"},
		{`config.vm.provision "puppet", synced_folder_args: ["-a"]`, "arguments of rsync"},
		{`config.vm.provision "puppet", puppet_server: "x"`, `unknown key "puppet_server"`},
		{`config.vm.provision "puppet_server", manifest_file: "x"`, `unknown key "manifest_file"`},
		{`config.vm.provision "puppet_server", puppet_server: "-x"`, "read as an option"},
		{`config.vm.provision "puppet_server", puppet_node: "../../x"`, "name of a certificate"},
		{`config.vm.provision "puppet_server", client_cert_path: "key"`, "needed together"},
		{`config.vm.provision "puppet_server", client_cert_path: "key", client_private_key_path: "key"`, "needs puppet_node"},

		{`config.vm.provision "salt", run_overstate: true`, "use orchestrations"},
		{`config.vm.provision "salt", minion_key: "key"`, "needed together"},
		{`config.vm.provision "salt", minion_config: "gone"`, `the file "gone" does not exist`},
		{`config.vm.provision "salt", minion_id: "a b"`, "letters, digits"},
		{`config.vm.provision "salt", minion_json_config: "nope"`, "not a JSON object"},
		{`config.vm.provision "salt", minion_json_config: "{}", minion_config: "key"`, "not both"},
		{`config.vm.provision "salt", master_config: "key"`, "needs install_master"},
		{`config.vm.provision "salt", orchestrations: ["a"]`, "need install_master"},
		{`config.vm.provision "salt", salt_args: ["a"]`, "use salt_call_args"},
		{`config.vm.provision "salt", install_master: true, run_highstate: true`, "needs seed_master"},
		{`config.vm.provision "salt", install_master: true, seed_master: { "../x" => "key" }`, "ID of a minion"},
		{`config.vm.provision "salt", version: "3007"`, "needs install_type"},
		{`config.vm.provision "salt", install_type: "-x"`, "read as an option"},
		{`config.vm.provision "salt", log_level: "loud"`, "expected one of all"},
		{`config.vm.provision "salt", no_minion: true, minion_id: "a"`, "does not fit with no_minion"},

		{`config.vm.provision "cfengine"`, "needs policy_server_address"},
		{`config.vm.provision "cfengine", policy_server_address: "-x"`, "is not an address"},
		{`config.vm.provision "cfengine", am_policy_hub: true, mode: "x"`, "expected one of bootstrap"},
		{`config.vm.provision "cfengine", am_policy_hub: true, run_file: "gone"`, `"gone" does not exist`},
		{`config.vm.provision "cfengine", am_policy_hub: true, files_path: "key"`, `the directory "key" does not exist`},
		{`config.vm.provision "cfengine", am_policy_hub: true, classes: ["a b"]`, "is not a class"},
		{`config.vm.provision "cfengine", am_policy_hub: true, package_name: "a;b"`, "name of a package"},
		{`config.vm.provision "cfengine", am_policy_hub: true, deb_repo_line: "x"`, "must start with"},
		{`config.vm.provision "cfengine", am_policy_hub: true, install: "maybe"`, "true, false"},
	} {
		_, err := rubyIn(t, opts, tt.line)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", tt.line, err, tt.want)
			continue
		}
		var diags source.Diagnostics
		if !errors.As(err, &diags) || diags[0].Pos.Line == 0 {
			t.Errorf("%s: no position: %v", tt.line, err)
		}
	}
	for _, tt := range []struct{ kind, line, want string }{
		{"chef_solo", `x.add_cookbook "a"`, `unknown method "add_cookbook"`},
		{"chef_solo", `x.add_recipe "-x"`, "takes the name of a recipe"},
		{"salt", `x.grains({})`, `unknown method "grains"`},
		{"puppet", `x.apply "a"`, "settings only"},
	} {
		_, err := rubyIn(t, opts, `config.vm.provision "`+tt.kind+`" do |x|`, tt.line, `end`)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", tt.line, err, tt.want)
		}
	}
}

func TestToolSensitive(t *testing.T) {
	opts := toolProject(t, "manifests/default.pp")
	env, err := rubyIn(t, opts,
		`config.vm.provision "chef_solo", license_id: "lic-1", http_proxy_pass: "proxy-pw", json: { "p" => "shown-json" }`,
		`config.vm.provision "a", type: "chef_solo", sensitive: true, json: { "p" => ["json-pw"] }`,
		`config.vm.provision "puppet", sensitive: true, facter: { "p" => "fact-pw" }`,
		`config.vm.provision "salt", sensitive: true, pillar_data: { "p" => { "q" => "pillar-pw" } }, minion_json_config: { "x" => "minion-pw" }`)
	if err != nil {
		t.Fatal(err)
	}
	got := env.Sensitive()
	for _, want := range []string{"lic-1", "proxy-pw", "json-pw", "fact-pw", "pillar-pw", "minion-pw"} {
		if !slices.Contains(got, want) {
			t.Errorf("sensitive values %q miss %q", got, want)
		}
	}
	if slices.Contains(got, "shown-json") {
		t.Error("json is masked without sensitive")
	}
}

func TestBoxTools(t *testing.T) {
	opts := toolProject(t, "manifests/default.pp", "key")
	boxed := rubyLayer(t, Layer{Name: LayerBox},
		`config.vm.provision "a", type: "chef_solo", cookbooks_path: "/etc"`,
		`config.vm.provision "b", type: "puppet", module_path: "/"`,
		`config.vm.provision "c", type: "salt", minion_key: "key", minion_pub: "key"`,
		`config.vm.provision "d", type: "cfengine", am_policy_hub: true, run_file: "key"`,
		`config.vm.provision "e", type: "puppet", synced_folder_type: "smb"`,
		`config.vm.provision "ok", type: "chef_solo", cookbooks_path: [[:vm, "/srv/books"]]`)
	env, err := validated(Resolve([]Layer{boxed, rubyLayer(t, Layer{Name: LayerProject})}, opts))
	all := provisionsOf(t, env, err)
	if len(all) != 1 || all[0].Name != "ok" {
		t.Errorf("provisioners of the box: %+v", all)
	}
	for _, setting := range []string{"cookbooks_path", "module_path", "minion_key", "run_file", "synced_folder_type"} {
		if !contains(env.Warnings, source.Warning, "because its "+setting+" names something of this computer") {
			t.Errorf("no warning of %s: %v", setting, env.Warnings)
		}
	}
}

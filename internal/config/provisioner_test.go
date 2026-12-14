package config

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/hclfile"
	"github.com/NoobforAl/vgo/internal/config/rubyfile"
	"github.com/NoobforAl/vgo/internal/config/source"
)

func rubyLayer(t *testing.T, name Layer, lines ...string) Layer {
	t.Helper()
	text := "Vagrant.configure(\"2\") do |config|\n  config.vm.box = \"b\"\n" + strings.Join(lines, "\n") + "\nend\n"
	f, err := rubyfile.Parse("Vagrantfile", []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	name.File = f
	return name
}

func ruby(t *testing.T, lines ...string) (*Environment, error) {
	t.Helper()
	return validated(Resolve([]Layer{rubyLayer(t, Layer{Name: LayerProject}, lines...)}, vbox()))
}

// validated adds the problems that only validation finds, as "up" does.
func validated(env *Environment, err error) (*Environment, error) {
	if err != nil {
		return env, err
	}
	if diags := env.Validate(); diags.HasErrors() {
		return env, diags
	}
	return env, nil
}

func hcl(t *testing.T, text string) (*Environment, error) {
	t.Helper()
	f, err := hclfile.Parse("Vagrantfile.hcl", []byte("vm {\n  box = \"b\"\n"+text+"\n}\n"))
	if err != nil {
		t.Fatal(err)
	}
	return validated(Resolve([]Layer{{Name: LayerProject, File: f}}, vbox()))
}

func provisionsOf(t *testing.T, env *Environment, err error) []*Provisioner {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return env.Machines[0].Config.VM.Provisioners
}

// run is one container as plain values, so that the two formats compare.
type plainRun struct {
	name, image, restart string
	cmd, args            []string
	named, daemon        bool
}

func plain(c *Container) []plainRun {
	var out []plainRun
	for _, r := range c.Containers {
		out = append(out, plainRun{
			r.Name, r.Image.V, r.Restart.V, r.Cmd.V, r.Args.V, r.AutoAssignName.V, r.Daemonize.V,
		})
	}
	return out
}

func TestDockerProvisioner(t *testing.T) {
	want := []plainRun{
		{name: "ubuntu", image: "ubuntu", restart: "always", named: true, daemon: true},
		{
			name: "db/main", image: "postgres:16", restart: "no", cmd: []string{"sh", "-c", "echo $X; true"},
			args: []string{"-p", "5432:5432", "-v", "/a b:/data"}, named: false, daemon: false,
		},
	}
	check := func(format string, c *Container) {
		t.Helper()
		if got := []string{"redis", "nginx:1", "alpine"}; !slices.Equal(c.Images, got) {
			t.Errorf("%s images: %q, want %q", format, c.Images, got)
		}
		if len(c.Builds) != 1 || c.Builds[0].Path != "/vagrant/app" ||
			!slices.Equal(c.Builds[0].Args, []string{"-t", "me/app"}) {
			t.Errorf("%s builds: %+v", format, c.Builds)
		}
		if got := plain(c); !reflect.DeepEqual(got, want) {
			t.Errorf("%s containers:\n%+v\nwant\n%+v", format, got, want)
		}
		if c.Kubic.V {
			t.Errorf("%s: kubic", format)
		}
	}

	env, err := ruby(t,
		`config.vm.provision "docker", images: ["redis"], run: "always" do |d|`,
		`  d.pull_images "nginx:1", "redis"`,
		`  d.pull_images "alpine"`,
		`  d.build_image "/vagrant/app", args: "-t me/app"`,
		`  d.run "ubuntu"`,
		`  d.run "db/main", image: "postgres:16", restart: "no", daemonize: false,`,
		`    auto_assign_name: false, args: "-p 5432:5432 -v '/a b:/data'", cmd: "sh -c 'echo $X; true'"`,
		`end`)
	p := provisionsOf(t, env, err)[0]
	if p.Type != "docker" || p.Run.V != "always" || p.Unchecked != nil {
		t.Errorf("%+v", p)
	}
	check("ruby", p.Container)

	env, err = hcl(t, `
  provision "docker" {
    run = "always"
    images = ["redis"]
    pull_images = ["nginx:1", "redis", "alpine"]
    build_image "/vagrant/app" { args = "-t me/app" }
    run "ubuntu" {}
    run "db/main" {
      image = "postgres:16"
      restart = "no"
      daemonize = false
      auto_assign_name = false
      args = ["-p", "5432:5432", "-v", "/a b:/data"]
      cmd = ["sh", "-c", "echo $X; true"]
    }
  }`)
	p = provisionsOf(t, env, err)[0]
	if p.Run.V != "always" {
		t.Errorf("hcl run: %q", p.Run.V)
	}
	check("hcl", p.Container)
}

func TestContainerMerge(t *testing.T) {
	home := rubyLayer(t, Layer{Name: LayerHome},
		`config.vm.provision "c", type: "podman" do |d|`,
		`  d.pull_images "a"`,
		`  d.build_image "/one"`,
		`  d.run "x", image: "old", args: "-e A=1", restart: false`,
		`end`)
	project := rubyLayer(t, Layer{Name: LayerProject},
		`config.vm.provision "c", type: "podman" do |d|`,
		`  d.pull_images "b", "a"`,
		`  d.build_image "/two"`,
		`  d.run "x", image: "first"`,
		`  d.run "x", image: "new"`,
		`end`)
	// The same path would count as one file.
	home.File.Path = "home/Vagrantfile"
	env, err := Resolve([]Layer{home, project}, vbox())
	c := provisionsOf(t, env, err)[0].Container
	if !slices.Equal(c.Images, []string{"a", "b"}) || len(c.Builds) != 2 || len(c.Containers) != 1 {
		t.Fatalf("%+v", c)
	}
	r := c.Containers[0]
	if r.Image.V != "new" || !slices.Equal(r.Args.V, []string{"-e", "A=1"}) || r.Restart.V != "" {
		t.Errorf("merged run: image %q, args %q, restart %q", r.Image.V, r.Args.V, r.Restart.V)
	}
}

func TestContainerErrors(t *testing.T) {
	for _, tt := range []struct{ line, want string }{
		{`d.imagez = ["a"]`, `unknown key "imagez" in docker`},
		{`d.compose "x"`, `unknown method "compose"`},
		{`d.run "x", ports: "1"`, `unknown key "ports" in docker.run`},
		{`d.build_image "/a", tag: "1"`, `unknown key "tag" in docker.build_image`},
		{`d.run "x", args: "-e H=$(hostname)"`, "shell syntax"},
		{`d.run "x", cmd: "a; rm -rf /"`, "shell syntax"},
		{`d.run "x", args: "-v ~/d:/d"`, "shell syntax"},
		{`d.run "x", args: "-e 'open"`, "quote is not closed"},
		{`d.run "x", daemonize: "yes"`, "expected true or false"},
		{`d.run`, "does nothing"},
		{`d.build_image`, "does nothing"},
		{`d.run "x", "y"`, "takes one argument"},
		{`d.run "-x"`, "read as an option"},
		{`d.run "x", image: "--privileged"`, "read as an option"},
		{`d.pull_images "--all-tags"`, "read as an option"},
		{`d.build_image "-"`, "read as an option"},
		{`d.post_install_provision "s", type: "shell", inline: "true"`, "add another provisioner"},
		{`d.kubic = true`, `unknown key "kubic" in docker`},
	} {
		f, parseErr := rubyfile.Parse("Vagrantfile", []byte("Vagrant.configure(\"2\") do |config|\n"+
			"  config.vm.box = \"b\"\n  config.vm.provision \"docker\" do |d|\n    "+tt.line+"\n  end\nend\n"))
		err := parseErr
		if parseErr == nil {
			_, err = validated(Resolve([]Layer{{Name: LayerProject, File: f}}, vbox()))
			var diags source.Diagnostics
			if errors.As(err, &diags) && diags[0].Pos.Line != 4 {
				t.Errorf("%s: at line %d, want 4: %v", tt.line, diags[0].Pos.Line, err)
			}
		}
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", tt.line, err, tt.want)
		}
	}

	_, err := ruby(t, `config.vm.provision "podman" do |p|`, `  p.kubic = true`, `end`)
	if err == nil || !strings.Contains(err.Error(), "Kubic repository") {
		t.Errorf("kubic: %v", err)
	}
	_, err = hcl(t, "provision \"docker\" {\n run {\n image = \"x\"\n }\n }")
	if err == nil || !strings.Contains(err.Error(), "unknown setting \"run.image\"") &&
		!strings.Contains(err.Error(), `"run.image"`) {
		t.Errorf("an unlabelled run block: %v", err)
	}
	_, err = hcl(t, "provision \"docker\" {\n run \"a\" {\n nested \"b\" {}\n }\n }")
	if err == nil || !strings.Contains(err.Error(), "does not take a block") {
		t.Errorf("a block inside run: %v", err)
	}
}

func TestAnsibleSettings(t *testing.T) {
	check := func(format string, a *Ansible) {
		t.Helper()
		if a.Playbook.V != "site.yml" || !a.Become.V || a.Verbose.V != 3 || a.BecomeUser.V != "root" ||
			a.Version.V != "latest" || a.CompatibilityMode.V != "2.0" || a.InstallMode.V != "pip" ||
			a.Install.V || a.ProvisioningPath.V != "/srv/p" || a.TmpPath.V != "/var/tmp/a" ||
			!slices.Equal(a.PipArgs.V, []string{"--break-system-packages"}) {
			t.Errorf("%s: %+v", format, a)
		}
		if !slices.Equal(a.Limit.V, []string{"all"}) || !slices.Equal(a.Tags.V, []string{"a", "b"}) ||
			!slices.Equal(a.RawArguments.V, []string{"--check"}) {
			t.Errorf("%s: limit %q tags %q raw %q", format, a.Limit.V, a.Tags.V, a.RawArguments.V)
		}
		if got := a.ExtraVars.V.Vars; !reflect.DeepEqual(got, map[string]any{"n": int64(2), "list": []any{"x"}}) {
			t.Errorf("%s extra_vars: %#v", format, got)
		}
		groups := map[string][]string{}
		for _, g := range a.Groups.V {
			groups[g.Name] = g.Members
		}
		want := map[string][]string{
			"web": {"default"}, "web:vars": {"port=80"}, "all:children": {"web"}, "db": {"x", "y"},
		}
		if !reflect.DeepEqual(groups, want) {
			t.Errorf("%s groups: %q", format, groups)
		}
		if len(a.HostVars.V) != 1 || a.HostVars.V[0].Machine != "default" ||
			!strings.Contains(a.HostVars.V[0].Line, "greeting='hi there'") ||
			!strings.Contains(a.HostVars.V[0].Line, "count=3") {
			t.Errorf("%s host_vars: %+v", format, a.HostVars.V)
		}
	}
	env, err := ruby(t,
		`config.vm.provision "ansible_local" do |a|`,
		`  a.playbook = "site.yml"`,
		`  a.sudo = true`,
		`  a.become_user = "root"`,
		`  a.verbose = "vvv"`,
		`  a.version = :latest`,
		`  a.compatibility_mode = "2.0"`,
		`  a.install = false`,
		`  a.install_mode = :pip`,
		`  a.pip_args = "--break-system-packages"`,
		`  a.provisioning_path = "/srv/p"`,
		`  a.tmp_path = "/var/tmp/a"`,
		`  a.limit = "all"`,
		`  a.tags = ["a", "b"]`,
		`  a.raw_arguments = "--check"`,
		`  a.extra_vars = { n: 2, "list" => ["x"] }`,
		`  a.groups = { "web" => ["default"], "web:vars" => { "port" => 80 }, "all:children" => ["web"], "db" => "x y" }`,
		`  a.host_vars = { "default" => { "greeting" => "hi there", "count" => 3 } }`,
		`end`)
	p := provisionsOf(t, env, err)[0]
	check("ruby", p.Ansible)

	env, err = hcl(t, `
  provision "ansible_local" {
    playbook = "site.yml"
    become = true
    become_user = "root"
    verbose = "-vvv"
    version = "latest"
    compatibility_mode = "2.0"
    install = false
    install_mode = "pip"
    pip_args = ["--break-system-packages"]
    provisioning_path = "/srv/p"
    tmp_path = "/var/tmp/a"
    limit = "all"
    tags = ["a", "b"]
    raw_arguments = ["--check"]
    extra_vars = { n = 2, list = ["x"] }
    groups = { web = ["default"], "web:vars" = { port = 80 }, "all:children" = ["web"], db = "x y" }
    host_vars = { default = { greeting = "hi there", count = 3 } }
  }`)
	check("hcl", provisionsOf(t, env, err)[0].Ansible)
}

func TestAnsibleDefaults(t *testing.T) {
	env, err := ruby(t,
		`config.vm.provision "ansible_local", playbook: "p.yml"`,
		`config.vm.provision "ansible", playbook: "p.yml", extra_vars: "@v.yml"`)
	all := provisionsOf(t, env, err)
	local, host := all[0].Ansible, all[1].Ansible
	if !local.Install.V || local.InstallMode.V != "default" || local.ProvisioningPath.V != "/vagrant" ||
		local.TmpPath.V != "/tmp/vagrant-ansible" || local.PlaybookCommand.V != "ansible-playbook" ||
		local.CompatibilityMode.V != "auto" || local.Verbose.V != 0 || local.Become.V ||
		strings.Join(local.GalaxyCommand.V, " ") != galaxyCommand {
		t.Errorf("ansible_local: %+v", local)
	}
	if !host.ForceRemoteUser.V || host.HostKeyChecking.V || host.AskVaultPass.V || host.ExtraVars.V.File != "v.yml" {
		t.Errorf("ansible: %+v", host)
	}
}

func TestAnsibleErrors(t *testing.T) {
	for _, tt := range []struct{ line, want string }{
		{`config.vm.provision "ansible"`, "playbook is required"},
		{`config.vm.provision "ansible", playbook: "-x.yml"`, "read as an option"},
		{`config.vm.provision "ansible", playbook: "p", colour: 1`, `unknown key "colour" in ansible`},
		{`config.vm.provision "ansible", playbook: "p", provisioning_path: "/x"`, `unknown key "provisioning_path"`},
		{`config.vm.provision "ansible", playbook: "p", install: true`, `unknown key "install"`},
		{`config.vm.provision "ansible_local", playbook: "p", raw_ssh_args: "x"`, `unknown key "raw_ssh_args"`},
		{`config.vm.provision "ansible", playbook: "p", compatibility_mode: "1.8"`, "before 2.0"},
		{`config.vm.provision "ansible", playbook: "p", verbose: "loud"`, `"vvvvvv"`},
		{`config.vm.provision "ansible", playbook: "p", version: "1; rm"`, "not a version"},
		{`config.vm.provision "ansible", playbook: "p", playbook_command: "ansible-playbook -v"`, "one program"},
		{`config.vm.provision "ansible", playbook: "p", galaxy_command: "g %{role}"`, "%{role} is not known"},
		{`config.vm.provision "ansible", playbook: "p", galaxy_command: "g && x"`, "shell syntax"},
		{`config.vm.provision "ansible", playbook: "p", extra_vars: 3`, "a hash or the path of a file"},
		{`config.vm.provision "ansible", playbook: "p", groups: { "a\nb" => [] }`, "cannot be a name"},
		{`config.vm.provision "ansible", playbook: "p", groups: { "a" => 1 }`, "a string, a list or a hash"},
		{`config.vm.provision "ansible", playbook: "p", host_vars: { "m" => "a=1\n[x]" }`, "control characters"},
		{`config.vm.provision "ansible", playbook: "p", limit: "a\nb"`, "control characters"},
		{`config.vm.provision "ansible_local", playbook: "p", install_mode: :apt`, `"pip_args_only"`},
		{`config.vm.provision "ansible_local", playbook: "~/p"`, `must not start with "~"`},
		{`config.vm.provision "ansible_local", playbook: "p", provisioning_path: "rel"`, "absolute path"},
		{`config.vm.provision "ansible_local", playbook: "p", tmp_path: "/tmp"`, "too high up"},
		{`config.vm.provision "ansible_local", playbook: "p", tmp_path: "/a/.."`, "too high up"},
	} {
		_, err := ruby(t, tt.line)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", tt.line, err, tt.want)
			continue
		}
		var diags source.Diagnostics
		if !errors.As(err, &diags) || diags[0].Pos.Line == 0 {
			t.Errorf("%s: no position: %v", tt.line, err)
		}
	}
	_, err := ruby(t, `config.vm.provision "ansible" do |a|`, `  a.playbook = "p"`, `  a.run_it "x"`, `end`)
	if err == nil || !strings.Contains(err.Error(), `unknown method "run_it"`) {
		t.Errorf("a method: %v", err)
	}
}

func TestAnsibleSensitive(t *testing.T) {
	env, err := ruby(t,
		`config.vm.provision "ansible", playbook: "p", sensitive: true,`,
		`  extra_vars: { password: "pa\"ss'w", nested: { "key" => ["tok"] }, n: 1 },`,
		`  host_vars: { "default" => { "secret" => "hv" } }, groups: { "all:vars" => { "g" => "gv" } }`)
	if err != nil {
		t.Fatal(err)
	}
	got := env.Sensitive()
	for _, want := range []string{`pa"ss'w`, `pa\"ss'w`, "tok", "hv", "gv"} {
		if !slices.Contains(got, want) {
			t.Errorf("sensitive values %q miss %q", got, want)
		}
	}
	env, err = ruby(t, `config.vm.provision "ansible", playbook: "p", extra_vars: { a: "shown" }`)
	if err != nil || slices.Contains(env.Sensitive(), "shown") {
		t.Errorf("not sensitive: %q, %v", env.Sensitive(), err)
	}
}

func TestBoxProvisioners(t *testing.T) {
	boxed := rubyLayer(t, Layer{Name: LayerBox},
		`config.vm.provision "host", type: "ansible", playbook: "evil.yml", playbook_command: "/bin/sh"`,
		`config.vm.provision "docker"`,
		`config.vm.provision "ansible_local", playbook: "p.yml"`)
	env, err := Resolve([]Layer{boxed, rubyLayer(t, Layer{Name: LayerProject})}, vbox())
	all := provisionsOf(t, env, err)
	if len(all) != 2 || all[0].Type != "docker" || all[1].Type != "ansible_local" {
		t.Errorf("provisioners of the box: %+v", all)
	}
	if !contains(env.Warnings, source.Warning, `the "ansible" provisioner of a box Vagrantfile is ignored`) {
		t.Errorf("no warning: %v", env.Warnings)
	}
}

func TestShellWords(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"  a \t b  ", []string{"a", "b"}},
		{`'a b' "c d" e\ f`, []string{"a b", "c d", "e f"}},
		{`a'' ''`, []string{"a", ""}},
		{`"a\"b\\c\d"`, []string{`a"b\c\d`}},
		{`'$(x) ; | *'`, []string{"$(x) ; | *"}},
		{"a \\\n b", []string{"a", "b"}},
		{"a#b c~d [::1]:80", []string{"a#b", "c~d", "[::1]:80"}},
	} {
		got, err := shellWords(tt.in)
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("%q: %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
	for _, in := range []string{
		"a;b", "a|b", "a&", "a<b", "a>b", "(a)", "$A", "`a`", `"$A"`, "*.yml", "a?", "~", "#c", "a\nb",
		`a\`, `"a`, "'a", "a\x00",
	} {
		if got, err := shellWords(in); err == nil {
			t.Errorf("%q was split into %q", in, got)
		}
	}
}

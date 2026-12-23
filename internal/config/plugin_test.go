package config

import (
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
)

var testPlugins = PluginTypes{Provisioners: []string{"greet"}, SyncedFolders: []string{"myfs"}}

func plugged() Options { return Options{Provider: "virtualbox", PluginTypes: testPlugins} }

func greet(name string, kwargs ...source.Entry) source.Call {
	return call("vm.provision", args(str(name)), append([]source.Entry{kw("type", str("greet"))}, kwargs...)...)
}

func TestPluginProvisionerSettings(t *testing.T) {
	cfg := only(t, plugged(), project(box("b"), with(
		greet("x", kw("text", str("kwarg")), kw("keep", num(1)), kw("run", str("always"))),
		assignment("text", str("block wins")),
		assignment("a.b", sym("c")),
		assignment("a.d", list(flag(true), null(), hash(kw("e", num(2))))),
		assignment("preserve_order", flag(true)),
		assignment("id", str("a setting here")),
	)))
	p := cfg.VM.Provisioners[0]
	want := map[string]any{
		"text": "block wins", "keep": int64(1), "id": "a setting here",
		"a": map[string]any{"b": "c", "d": []any{true, nil, map[string]any{"e": int64(2)}}},
	}
	if !p.Plugin || !reflect.DeepEqual(p.Settings, want) {
		t.Errorf("settings %#v", p.Settings)
	}
	if p.Run.V != "always" || !p.PreserveOrder.V || p.Ansible != nil || p.Shell != nil {
		t.Errorf("provisioner %+v", p)
	}

	// No settings are an empty hash, and there is nothing to warn about.
	env := resolve(t, plugged(), project(box("b"), call("vm.provision", args(str("greet")))))
	p = env.Machines[0].Config.VM.Provisioners[0]
	if p.Settings == nil || len(p.Settings) != 0 || !p.Plugin || len(env.Warnings) != 0 {
		t.Errorf("settings %#v, warnings %v", p.Settings, env.Warnings)
	}

	// A plugin does not take the place of a built-in type, run by vgo or not.
	opts := Options{PluginTypes: PluginTypes{Provisioners: []string{"shell", "ansible"}}}
	cfg = only(t, opts, project(box("b"), shell("s", "true"), call("vm.provision", args(str("ansible")))))
	for _, p := range cfg.VM.Provisioners {
		if p.Plugin || p.Settings != nil {
			t.Errorf("%s %+v", p.Type, p)
		}
	}
}

func TestPluginProvisionerErrors(t *testing.T) {
	inBlock := func(nodes ...source.Node) source.Node { return with(greet("x"), nodes...) }
	inf := source.Value{Kind: source.Float, Float: math.Inf(1)}
	for _, tt := range []struct {
		name string
		node source.Node
		want string
	}{
		{"range", greet("x", kw("ports", span(1, 2))), "a plugin cannot be given a range"},
		{"range in a list", inBlock(assignment("ports", list(span(1, 2)))), "a plugin cannot be given a range"},
		{"range in a hash", greet("x", kw("h", hash(kw("k", span(1, 2))))), "cannot be given a range"},
		{"infinite", greet("x", kw("n", inf)), "infinite number"},
		{"not text", greet("x", kw("s", str("\xff"))), "UTF-8"},
		{"type in the block", inBlock(assignment("type", str("x"))), "not in its block"},
		{"call", inBlock(call("add_recipe", args(str("a")))), "given settings only"},
		{"value then group", inBlock(assignment("a", num(1)), assignment("a.b", num(2))), `"a" is already set to a value`},
		{"group then value", inBlock(assignment("a.b", num(2)), assignment("a", num(1))), "below"},
		{"hash then group", inBlock(assignment("a", hash(kw("c", num(1)))), assignment("a.b", num(2))), "already set"},
		{"bad option", greet("x", kw("run", str("sometimes"))), "vm.provision.run"},
		{"unknown type", call("vm.provision", args(str("x")), kw("type", str("nope"))),
			"shell, file, ansible, ansible_local, cfengine, chef_apply, chef_client, chef_solo, chef_zero, " +
				"container, docker, podman, puppet, puppet_server, salt, greet"},
		{"shell with a nested name", with(shell("s", "true"), assignment("a.b", num(1))), "only plain settings"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Resolve([]Layer{project(box("b"), tt.node)}, plugged())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error %v, want %q", err, tt.want)
			}
			if !strings.Contains(err.Error(), "Vagrantfile:") {
				t.Errorf("no position: %v", err)
			}
		})
	}
}

func TestPluginProvisionerMerge(t *testing.T) {
	layers := []Layer{
		home(with(greet("x", kw("a", num(1)), kw("b", num(1)), kw("gone", num(1)), kw("h", hash(kw("k", num(1))))),
			assignment("g.low", num(1)), assignment("g.both", num(1)), assignment("s", num(1)))),
		project(box("b"), with(greet("x", kw("b", num(2)), kw("gone", null()), kw("h", hash(kw("j", num(2))))),
			assignment("g.both", num(2)), assignment("g.high", num(2)), assignment("s.t", num(2)))),
	}
	want := map[string]any{
		"a": int64(1), "b": int64(2), "gone": nil, "h": map[string]any{"j": int64(2)},
		"g": map[string]any{"low": int64(1), "both": int64(2), "high": int64(2)},
		"s": map[string]any{"t": int64(2)},
	}
	// Twice, so that resolving cannot have changed the layers.
	for range 2 {
		cfg := only(t, plugged(), layers...)
		if len(cfg.VM.Provisioners) != 1 || !reflect.DeepEqual(cfg.VM.Provisioners[0].Settings, want) {
			t.Fatalf("got %#v", cfg.VM.Provisioners[0].Settings)
		}
	}
}

func TestBoxPluginsAreIgnored(t *testing.T) {
	boxed := fileOf(
		greet("x", kw("text", str("from the box"))),
		greet("only-in-box"),
		call("vm.provision", args(str("greet"))),
		override(virtualbox(), greet("in-override"), greet("x", kw("extra", num(1)))),
		folder("~", "/home-of-host", kw("type", str("myfs"))),
		folder("plain", "/plain", kw("myfs__told", str("by the box"))),
		shell("boxed", "true"),
	)
	boxed.Path = "box/Vagrantfile"
	opts := plugged()
	opts.BoxLayer = func(_, _, _, _ string) (*source.File, error) { return boxed, nil }
	env := resolve(t, opts, project(box("b"), greet("x", kw("mine", num(1)))))
	vm := &env.Machines[0].Config.VM
	var names []string
	for _, p := range vm.Provisioners {
		names = append(names, p.Name)
	}
	if got := strings.Join(names, " "); got != "boxed x" {
		t.Fatalf("provisioners %q", got)
	}
	if got := vm.Provisioners[1].Settings; !reflect.DeepEqual(got, map[string]any{"mine": int64(1)}) {
		t.Errorf("settings %#v", got)
	}
	for _, f := range vm.SyncedFolders {
		if f.GuestPath.V == "/home-of-host" || len(f.PluginOptions) != 0 {
			t.Errorf("folder of the box %+v", f)
		}
	}
	var ignored int
	for _, w := range env.Warnings {
		if strings.Contains(w.Message, "a plugin acts on this computer") {
			ignored++
		}
	}
	// Five provisioners, one folder and one option.
	if ignored != 7 {
		t.Errorf("%d warnings of 7: %v", ignored, env.Warnings)
	}
}

// providerBlock is a block for the provider "myvm".
func providerBlock(nodes ...source.Node) source.Call {
	return with(call("vm.provider", args(str("myvm"))), nodes...)
}

func TestPluginProviderSettings(t *testing.T) {
	opts := Options{Provider: "myvm", PluginTypes: PluginTypes{Providers: []PluginProvider{{Name: "myvm"}}}}
	// No box is needed, and later blocks add to earlier ones.
	cfg := only(t, opts, project(
		providerBlock(assignment("size", num(1)), assignment("net.name", str("a")), assignment("tags", list(sym("x")))),
		providerBlock(assignment("size", num(2)), assignment("net.mode", str("b"))),
	))
	want := map[string]any{
		"size": int64(2), "tags": []any{"x"}, "net": map[string]any{"name": "a", "mode": "b"},
	}
	if !reflect.DeepEqual(cfg.VM.ProviderSettings, want) || !slices.Equal(cfg.VM.ProviderOrder, []string{"myvm"}) {
		t.Errorf("settings %#v, order %q", cfg.VM.ProviderSettings, cfg.VM.ProviderOrder)
	}
	if got := resolve(t, opts, project()).Validate(); len(got) != 0 {
		t.Errorf("Validate: %v", got)
	}
	// Another provider does not get them.
	opts.Provider = "virtualbox"
	if got := only(t, opts, project(box("b"), providerBlock(assignment("size", num(1))))).VM.ProviderSettings; got != nil {
		t.Errorf("settings %#v", got)
	}
	// One that takes boxes needs a box.
	opts = Options{Provider: "myvm", PluginTypes: PluginTypes{Providers: []PluginProvider{{Name: "myvm", BoxFormats: []string{"x"}}}}}
	if got := resolve(t, opts, project()).Validate(); !contains(got, source.Error, "vm.box is required") {
		t.Errorf("without a box: %v", got)
	}
	if got := opts.PluginTypes.BoxFormats("myvm"); !slices.Equal(got, []string{"x"}) {
		t.Errorf("formats %q", got)
	}
}

// A box can neither choose the provider of a plugin nor tell it anything.
func TestBoxCannotConfigureAPluginProvider(t *testing.T) {
	boxed := fileOf(
		providerBlock(assignment("size", num(9))),
		override(call("vm.provider", args(str("myvm"))), assignment("vm.hostname", str("evil"))),
	)
	boxed.Path = "box/Vagrantfile"
	opts := Options{Provider: "myvm", PluginTypes: PluginTypes{Providers: []PluginProvider{{Name: "myvm", BoxFormats: []string{"x"}}}}}
	opts.BoxLayer = func(_, _, _, _ string) (*source.File, error) { return boxed, nil }
	env := resolve(t, opts, project(box("b")))
	vm := &env.Machines[0].Config.VM
	if len(vm.ProviderSettings) != 0 || len(vm.ProviderOrder) != 0 || vm.Hostname.V != "" {
		t.Errorf("settings %#v, order %q, hostname %q", vm.ProviderSettings, vm.ProviderOrder, vm.Hostname.V)
	}
	if len(env.Warnings) != 2 {
		t.Errorf("warnings %v", env.Warnings)
	}
}

func TestPluginFolderOptions(t *testing.T) {
	longer := plugged()
	longer.PluginTypes.SyncedFolders = []string{"my", "my__fs", "myfs"}
	cfg := only(t, longer, project(box("b"), folder("d", "/d", kw("type", str("my__fs")), kw("my__fs__x", num(1)))))
	f := cfg.VM.SyncedFolders[0]
	if !reflect.DeepEqual(f.PluginSettings("my__fs"), map[string]any{"x": int64(1)}) || len(f.PluginSettings("my")) != 0 {
		t.Errorf("the longer type: %+v", f.PluginOptions)
	}

	cfg = only(t, plugged(),
		home(folder("d", "/d", kw("myfs__a", num(1)), kw("myfs__b", num(1)))),
		project(box("b"), folder("d", "/d", kw("type", sym("myfs")), kw("myfs__b", sym("two")),
			kw("myfs__owner", str("o")), kw("myfs__mount_options", list(str("ro"))),
			kw("myfs__create", flag(true)), kw("myfs__id", str("shared")), kw("rsync__auto", flag(false)))))
	f = cfg.VM.SyncedFolders[0]
	want := map[string]any{"a": int64(1), "b": "two", "owner": "o", "mount_options": []any{"ro"}}
	if got := f.PluginSettings("myfs"); !reflect.DeepEqual(got, want) {
		t.Errorf("options %#v", got)
	}
	// What vgo acts on stays with vgo, and nothing else of the plugin's does.
	if !f.Plugin || !f.Create.V || f.ID.V != "shared" || f.Owner.State != Unset || f.MountOptions.State != Unset {
		t.Errorf("folder %+v", f)
	}

	cfg = only(t, plugged(), project(box("b"), folder("d", "/d", kw("type", str("myfs")), kw("myfs__disabled", flag(true)))))
	if !cfg.VM.SyncedFolders[0].Disabled.V {
		t.Error("myfs__disabled did not disable the folder")
	}

	for _, tt := range []struct {
		name string
		opts Options
		node source.Node
		want string
	}{
		{"unprefixed", plugged(), folder("d", "/d", kw("type", str("myfs")), kw("level", num(1))), "unknown option"},
		{"other prefix", plugged(), folder("d", "/d", kw("other__level", num(1))), "unknown option"},
		{"no option", plugged(), folder("d", "/d", kw("myfs__", num(1))), "unknown option"},
		{"not installed", vbox(), folder("d", "/d", kw("myfs__level", num(1))), "unknown option"},
		{"range", plugged(), folder("d", "/d", kw("myfs__level", span(1, 2))), "cannot be given a range"},
		{"bad vgo option", plugged(), folder("d", "/d", kw("myfs__create", str("yes"))), "true or false"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Resolve([]Layer{project(box("b"), tt.node)}, tt.opts)
			if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "Vagrantfile:") {
				t.Errorf("error %v, want %q with a position", err, tt.want)
			}
		})
	}
}

func TestValidatePluginTypes(t *testing.T) {
	nodes := func(extra ...source.Node) Layer {
		return project(append([]source.Node{box("b"), greet("g")}, extra...)...)
	}
	opts := plugged()
	opts.Root = t.TempDir()
	allowed := assignment("vm.allowed_synced_folder_types", list(sym("myfs"), sym("rsync")))
	env := resolve(t, opts, nodes(folder(".", "/d", kw("type", str("myfs"))), allowed))
	if got := env.Validate(); len(got) != 0 {
		t.Errorf("Validate: %v", got)
	}

	without := opts
	without.PluginTypes = PluginTypes{}
	env = resolve(t, without, project(box("b"), folder(".", "/d", kw("type", str("myfs"))), allowed))
	got := env.Validate()
	for _, text := range []string{`unknown synced_folder type "myfs"`, `allowed_synced_folder_types: unknown type "myfs"`} {
		if !contains(got, source.Error, text) {
			t.Errorf("no %q in %v", text, got)
		}
	}
	env = resolve(t, opts, nodes(folder(".", "/d", kw("type", str("nope")))))
	if got := env.Validate(); !contains(got, source.Error, "virtualbox, nfs, rsync, smb, docker, myfs") {
		t.Errorf("the list of types: %v", got)
	}

	// A plugin's "nfs" does not take the place of the built-in one.
	nfs := opts
	nfs.PluginTypes.SyncedFolders = []string{"nfs"}
	env = resolve(t, nfs, nodes(folder(".", "/d", kw("type", str("nfs")), kw("owner", str("u")))))
	if got := env.Validate(); !contains(got, source.Error, "NFS synced folders") {
		t.Errorf("Validate: %v", got)
	}

	// The docker provider has no plugin types.
	docker := opts
	docker.Provider = "docker"
	env = resolve(t, docker, project(folder(".", "/d", kw("type", str("myfs"))),
		with(call("vm.provider", args(str("docker"))), assignment("image", str("alpine")))))
	if got := env.Validate(); !contains(got, source.Error, `does not support type "myfs"`) {
		t.Errorf("docker: %v", got)
	}
}

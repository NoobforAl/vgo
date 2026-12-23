package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// spaced joins values with a space between each.
func spaced(v ...any) string { return strings.TrimSuffix(fmt.Sprintln(v...), "\n") }

func TestDefaults(t *testing.T) {
	cfg := only(t, vbox(), project(box("a")))
	vm := cfg.VM
	got := spaced(vm.BootTimeout.V, vm.GracefulHaltTimeout.V, vm.BoxArchitecture.V, vm.BoxCheckUpdate.V,
		vm.AllowHostsModification.V, vm.CloudInitFirstBootOnly.V, vm.UsablePortRange.V,
		cfg.SSH.GuestPort.V, cfg.SSH.Shell.V, cfg.SSH.Default.Username.V, cfg.SSH.Default.Port.V,
		cfg.SSH.Default.RemoteUser.V, cfg.SSH.VerifyHostKey.V, cfg.SSH.ConnectTimeout.V, cfg.Vagrant.Host.V)
	want := "300 60 auto true true true {2200 2250} 22 bash -l vagrant 22 vagrant never 15 detect"
	if got != want {
		t.Errorf("defaults = %q, want %q", got, want)
	}
	if _, ok := vm.Hostname.Get(); ok {
		t.Error("hostname should have no value")
	}
	if len(vm.Networks) != 1 || vm.Networks[0].ID != "ssh" || vm.Networks[0].Host.V != 2222 || !vm.Networks[0].AutoCorrect.V {
		t.Errorf("implicit ssh forward = %+v", vm.Networks)
	}
	if len(vm.SyncedFolders) != 1 || vm.SyncedFolders[0].Name != "/vagrant" || vm.SyncedFolders[0].HostPath.V != "." {
		t.Errorf("implicit folder = %+v", vm.SyncedFolders)
	}
	a := vm.VirtualBox.NetworkAdapters
	if len(a) != 1 || a[0].Slot != 1 || a[0].Type != "nat" || vm.VirtualBox.GUI.V {
		t.Errorf("virtualbox defaults = %+v", vm.VirtualBox)
	}
}

func TestBoxCheckUpdateEnvironment(t *testing.T) {
	opts := vbox()
	opts.LookupEnv = func(name string) (string, bool) { return "1", name == "VAGRANT_BOX_UPDATE_CHECK_DISABLE" }
	if only(t, opts, project(box("a"))).VM.BoxCheckUpdate.V {
		t.Error("the environment variable should turn update checks off")
	}
}

func TestScalarMerge(t *testing.T) {
	tests := []struct {
		name          string
		home, project []source.Node
		state         State
		value         string
	}{
		{"later wins", []source.Node{assignment("vm.hostname", str("a"))}, []source.Node{assignment("vm.hostname", str("b"))}, Set, "b"},
		{"unset keeps", []source.Node{assignment("vm.hostname", str("a"))}, nil, Set, "a"},
		{"null overrides", []source.Node{assignment("vm.hostname", str("a"))}, []source.Node{assignment("vm.hostname", null())}, Null, ""},
		{"host_name alias", nil, []source.Node{assignment("vm.host_name", str("c"))}, Set, "c"},
		{"never written", nil, nil, Unset, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := only(t, vbox(), home(tc.home...), project(append(tc.project, box("a"))...))
			h := cfg.VM.Hostname
			if h.State != tc.state || h.V != tc.value || h.Or("none") == "" {
				t.Errorf("hostname = %+v, want state %v value %q", h, tc.state, tc.value)
			}
		})
	}
}

func TestNullAndDefaults(t *testing.T) {
	cfg := only(t, vbox(), home(assignment("vm.boot_timeout", num(9)), assignment("ssh.insert_key", flag(true))),
		project(box("a"), assignment("vm.boot_timeout", null()), assignment("ssh.insert_key", null())))
	if cfg.VM.BootTimeout.V != 300 {
		t.Errorf("boot_timeout = %d, want the default", cfg.VM.BootTimeout.V)
	}
	if cfg.SSH.InsertKey.V {
		t.Error("a nil boolean stays false")
	}
}

func TestSSHMerge(t *testing.T) {
	cfg := only(t, vbox(),
		home(assignment("ssh.default.username", str("u")), assignment("ssh.username", str("me"))),
		project(box("a"), assignment("ssh.default.password", str("p")), assignment("ssh.guest_port", num(2)),
			assignment("ssh.verify_host_key", sym("very")), assignment("ssh.forward_env", list(str("A"))),
			assignment("ssh.private_key_path", str("k"))))
	s := cfg.SSH
	got := spaced(s.Default.Username.V, s.Default.Password.V, s.Default.Port.V, s.RemoteUser.V,
		s.VerifyHostKey.V, s.ForwardEnv.V, s.PrivateKeyPath.V)
	if want := "u p 2 me accept_new [A] [k]"; got != want {
		t.Errorf("ssh = %q, want %q", got, want)
	}
}

func TestParanoid(t *testing.T) {
	cfg := only(t, vbox(), project(box("a"), assignment("ssh.paranoid", flag(true)), assignment("ssh.default.paranoid", flag(false))))
	if cfg.SSH.VerifyHostKey.V != "accepts_new_or_local_tunnel" || cfg.SSH.Default.VerifyHostKey.V != "never" {
		t.Errorf("verify_host_key = %q and %q", cfg.SSH.VerifyHostKey.V, cfg.SSH.Default.VerifyHostKey.V)
	}
}

func forwards(vm VM) string {
	var out []string
	for _, n := range vm.Networks {
		out = append(out, fmt.Sprintf("%s:%d>%d:%s:%t", n.ID, n.Guest.V, n.Host.V, n.HostIP.V, n.AutoCorrect.V))
	}
	return strings.Join(out, " ")
}

func TestNetworkMerge(t *testing.T) {
	ssh := "ssh:22>2222:127.0.0.1:true"
	fp := func(kv ...source.Entry) source.Call { return network("forwarded_port", kv...) }
	tests := []struct {
		name          string
		home, project []source.Node
		want          string
	}{
		{
			"same key in one block merges options",
			nil,
			[]source.Node{fp(kw("guest", num(80)), kw("host", num(8080)), kw("auto_correct", flag(true))), fp(kw("host", num(8080)), kw("guest", num(81)))},
			"tcp8080:81>8080::true " + ssh,
		},
		{
			"across layers the entry is replaced in place",
			[]source.Node{fp(kw("id", str("web")), kw("guest", num(80)), kw("host", num(1)), kw("auto_correct", flag(true))), fp(kw("guest", num(2)), kw("host", num(2)))},
			[]source.Node{fp(kw("id", str("web")), kw("guest", num(90)), kw("host", str("9")))},
			"web:90>9::false tcp2:2>2::false " + ssh,
		},
		{
			"the id comes from host_ip, protocol and host",
			[]source.Node{fp(kw("guest", num(1)), kw("host", num(5)))},
			[]source.Node{fp(kw("guest", num(2)), kw("host", num(5)), kw("protocol", str("udp")))},
			"tcp5:1>5::false udp5:2>5::false " + ssh,
		},
		{
			"an entry with id ssh replaces the implicit one",
			nil,
			[]source.Node{fp(kw("id", str("ssh")), kw("guest", num(22)), kw("host", num(2000)))},
			"ssh:22>2000::false",
		},
		{
			"winrm adds its forwards",
			nil,
			[]source.Node{assignment("vm.communicator", sym("winrm"))},
			"winrm:5985>55985:127.0.0.1:true winrm-ssl:5986>55986:127.0.0.1:true " + ssh,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := only(t, vbox(), home(tc.home...), project(append(tc.project, box("a"))...))
			if got := forwards(cfg.VM); got != tc.want {
				t.Errorf("networks = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPrivateNetworksAccumulate(t *testing.T) {
	cfg := only(t, vbox(),
		home(network("private_network", kw("ip", str("10.0.0.2"))), network("private_network", kw("id", str("x")), kw("ip", str("10.0.0.3")))),
		project(box("a"), network("private_network", kw("ip", str("10.0.0.4"))),
			network("private_network", kw("id", str("x")), kw("type", sym("dhcp")), kw("virtualbox__intnet", flag(true)), kw("libvirt__x", num(1))),
			network("private_network", kw("adapter", num(3)), kw("virtualbox__adapter", num(4)))))
	n := cfg.VM.Networks
	got := spaced(n[0].IP.V, n[1].IP.State == Unset, n[1].AddressType.V, n[1].IntNet.V, n[2].IP.V, n[3].Adapter.V, n[3].AutoConfig.V)
	if want := "10.0.0.2 true dhcp intnet 10.0.0.4 4 true"; got != want {
		t.Errorf("networks = %q, want %q", got, want)
	}
}

func TestSyncedFolderMerge(t *testing.T) {
	show := func(vm VM) string {
		var out []string
		for _, f := range vm.SyncedFolders {
			out = append(out, fmt.Sprintf("%s|%s|%s|%s|%t", f.Name, f.HostPath.V, f.GuestPath.V, f.Owner.V, f.Disabled.V))
		}
		return strings.Join(out, " ")
	}
	implicit := " /vagrant|.|/vagrant||false"
	tests := []struct {
		name          string
		home, project []source.Node
		want          string
	}{
		{
			"options merge by name",
			[]source.Node{folder("a", "/g/", kw("owner", str("o")))},
			[]source.Node{folder("b", "/g/")},
			"/g/|b|/g|o|false" + implicit,
		},
		{
			"a later call enables a disabled folder again",
			[]source.Node{folder("a", "/g", kw("disabled", flag(true)))},
			[]source.Node{folder("a", "/g")},
			"/g|a|/g||false" + implicit,
		},
		{
			"disabling the implicit folder",
			nil,
			[]source.Node{folder(".", "/vagrant", kw("disabled", flag(true)))},
			"/vagrant|.|/vagrant||true",
		},
		{
			"sharing . elsewhere drops the implicit folder",
			nil,
			[]source.Node{folder(".", "/srv")},
			"/srv|.|/srv||false",
		},
		{
			"name option",
			[]source.Node{folder("a", "/g", kw("name", str("n")))},
			[]source.Node{folder("b", "/h", kw("name", str("n")))},
			"n|b|/h||false" + implicit,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := only(t, vbox(), home(tc.home...), project(append(tc.project, box("a"))...))
			if got := show(cfg.VM); got != tc.want {
				t.Errorf("folders = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSyncedFolderTypeOptions(t *testing.T) {
	cfg := only(t, vbox(), project(box("a"),
		folder("a", "/a", kw("nfs", flag(true)), kw("mount_options", list(str("x"))), kw("nfs__mount_options", list(str("y")))),
		call("vm.synced_folder", args(str("b")), kw("guestpath", str("/b")), kw("smb__owner", str("s")), kw("smb_password", str("hunter2")))))
	a, b := cfg.VM.SyncedFolders[0], cfg.VM.SyncedFolders[1]
	if a.Type.V != "nfs" || !slices.Equal(a.MountOptions.V, []string{"y"}) {
		t.Errorf("a = %q %v", a.Type.V, a.MountOptions.V)
	}
	if b.Owner.State != Unset || b.ForType("smb").Owner.V != "s" || b.GuestPath.V != "/b" {
		t.Errorf("b = %+v", b)
	}
}

func provisioners(vm VM) string {
	var out []string
	for _, p := range vm.Provisioners {
		s := p.Name
		if p.Shell != nil {
			s += "=" + p.Shell.Inline.V + p.Shell.UploadPath.V
		}
		out = append(out, s+"/"+p.Run.V)
	}
	return strings.Join(out, " ")
}

func TestProvisionerMerge(t *testing.T) {
	unnamed := func(s string) source.Call { return call("vm.provision", args(str("shell")), kw("inline", str(s))) }
	tests := []struct {
		name          string
		home, project []source.Node
		want          string
	}{
		{
			"a redefinition moves to the later place and merges",
			[]source.Node{shell("a", "1", kw("run", str("always")), kw("upload_path", str("!"))), shell("b", "2")},
			[]source.Node{shell("c", "3"), shell("a", "4")},
			"b=2/once c=3/once a=4!/always",
		},
		{
			"preserve_order keeps the place",
			[]source.Node{shell("a", "1"), shell("b", "2")},
			[]source.Node{shell("c", "3"), shell("a", "", kw("preserve_order", flag(true)), kw("run", sym("never")))},
			"a=1/never b=2/once c=3/once",
		},
		{
			"unnamed only append",
			[]source.Node{unnamed("1")},
			[]source.Node{unnamed("2")},
			"=1/once =2/once",
		},
		{
			"same name in one block is one provisioner",
			nil,
			[]source.Node{shell("a", "1"), shell("b", "2"), shell("a", "3")},
			"a=3/once b=2/once",
		},
		{
			"a different type in a later layer replaces",
			[]source.Node{shell("a", "1")},
			[]source.Node{call("vm.provision", args(str("a")), kw("type", str("file")), kw("source", str("s")), kw("destination", str("d")))},
			"a/once",
		},
		{
			"the deprecated id names it",
			[]source.Node{shell("a", "1")},
			[]source.Node{call("vm.provision", args(str("shell")), kw("id", str("a")), kw("inline", str("2")))},
			"a=2/once",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := only(t, vbox(), home(tc.home...), project(append(tc.project, box("a"))...))
			if got := provisioners(cfg.VM); got != tc.want {
				t.Errorf("provisioners = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestProvisionerForms(t *testing.T) {
	cfg := only(t, vbox(), project(box("a"),
		with(call("vm.provision", args(sym("shell"))), assignment("inline", str("x")),
			assignment("args", list(str("a"), num(2))), assignment("env", hash(kw("A", num(1)), kw("B", null())))),
		with(call("vm.provision", args(str("chef_solo"))), call("add_recipe", args(str("r")))),
		call("vm.provision", args(str("shell")), kw("inline", str("y")), kw("args", str("-a -b")), kw("before", str("each"))),
	))
	p := cfg.VM.Provisioners
	if got := spaced(p[0].Shell.Args.V, p[0].Shell.Env.V, p[0].Shell.Privileged.V, p[0].Shell.PowershellArgs.V); got !=
		"{[a 2] true} [{A 1} {B }] true -ExecutionPolicy Bypass" {
		t.Errorf("shell = %s", got)
	}
	if got := spaced(p[1].Chef.RunList.V); got != "[recipe[r]]" {
		t.Errorf("chef settings = %s", got)
	}
	if p[2].Shell.Args.V.List || !p[2].Before.V.Each {
		t.Errorf("third = %+v %+v", p[2].Shell.Args.V, p[2].Before.V)
	}
}

func TestProviderMerge(t *testing.T) {
	adapter := func(slot int64, kind string) source.Call { return call("network_adapter", args(num(slot), sym(kind))) }
	env := resolve(t, vbox(),
		home(call("vm.provider", args(str("hyperv"))), virtualbox(assignment("memory", num(512)), adapter(2, "bridged"), assignment("gui", flag(true)))),
		project(box("a"), virtualbox(
			assignment("cpus", str("2")),
			call("customize", args(list(str("modifyvm"), sym("id"), str("--vram"), num(8)))),
			call("customize", args(str("post-boot"), list(str("x"), str(":id")))),
			adapter(3, "intnet"),
		), with(call("vm.provider", args(str("vmware"))), assignment("x", num(1))),
			with(call("vm.provider", args(str("docker"))), assignment("image", str("i")))))
	vm := env.Machines[0].Config.VM
	var cmds []string
	for _, c := range vm.VirtualBox.Customizations {
		words := c.Event
		for _, a := range c.Command {
			if a.ID {
				words += " :id"
			} else {
				words += " " + a.Text
			}
		}
		cmds = append(cmds, words)
	}
	want := []string{
		"pre-boot modifyvm :id --memory 512", "pre-boot modifyvm :id --cpus 2",
		"pre-boot modifyvm :id --vram 8", "post-boot x :id",
	}
	if !slices.Equal(cmds, want) {
		t.Errorf("customizations = %q", cmds)
	}
	var slots []string
	for _, a := range vm.VirtualBox.NetworkAdapters {
		slots = append(slots, fmt.Sprint(a.Slot, a.Type))
	}
	if got := strings.Join(slots, " "); got != "1nat 2bridged 3intnet" || !vm.VirtualBox.GUI.V {
		t.Errorf("adapters = %q, gui = %v", got, vm.VirtualBox.GUI.V)
	}
	if got := strings.Join(vm.ProviderOrder, " "); got != "hyperv virtualbox vmware docker" {
		t.Errorf("order = %q", got)
	}
	for _, text := range []string{`"vmware" is not supported`} {
		if !contains(env.Warnings, source.Warning, text) {
			t.Errorf("no warning %q in %v", text, env.Warnings)
		}
	}
}

func TestProviderOverride(t *testing.T) {
	cfg := only(t, vbox(), project(
		override(virtualbox(), assignment("vm.hostname", str("override")), assignment("ssh.username", str("o"))),
		override(call("vm.provider", args(str("hyperv"))), assignment("vm.guest", sym("linux"))),
		define("default", []source.Node{box("a"), assignment("vm.hostname", str("machine"))}),
	))
	if cfg.VM.Hostname.V != "override" || cfg.SSH.Username.V != "o" || cfg.VM.Guest.State != Unset {
		t.Errorf("override not applied: %+v %+v", cfg.VM.Hostname, cfg.VM.Guest)
	}
}

func boxes(files map[string]*source.File, seen *[]string) func(string, string, string, string) (*source.File, error) {
	return func(name, ver, arch, provider string) (*source.File, error) {
		if seen != nil {
			*seen = append(*seen, strings.Join([]string{name, ver, arch, provider}, ","))
		}
		return files[name], nil
	}
}

func TestBoxLayer(t *testing.T) {
	files := map[string]*source.File{
		"a": fileOf(assignment("vm.base_mac", str("mac-a")), assignment("vm.hostname", str("from-box")), define("x", nil)),
		"b": fileOf(assignment("vm.base_mac", str("mac-b"))),
	}
	t.Run("lowest layer", func(t *testing.T) {
		var seen []string
		opts := vbox()
		opts.BoxLayer = boxes(files, &seen)
		env := resolve(t, opts, project(box("a"), assignment("vm.box_version", str("1.0,")), assignment("vm.hostname", str("mine"))))
		vm := env.Machines[0].Config.VM
		if vm.BaseMAC.V != "mac-a" || vm.Hostname.V != "mine" || vm.BoxVersion.V != "1.0" {
			t.Errorf("vm = %q %q %q", vm.BaseMAC.V, vm.Hostname.V, vm.BoxVersion.V)
		}
		if !slices.Equal(seen, []string{"a,1.0,auto,virtualbox"}) {
			t.Errorf("lookups = %q", seen)
		}
		if !contains(env.Warnings, source.Warning, "box Vagrantfile has no effect") {
			t.Errorf("warnings = %v", env.Warnings)
		}
	})
	// Vagrant reads the configuration without boxes to choose the default
	// provider, so the providers a box names do not count; their settings do.
	t.Run("box providers do not choose the default", func(t *testing.T) {
		opts := vbox()
		opts.BoxLayer = boxes(map[string]*source.File{"c": fileOf(
			call("vm.provider", args(str("hyperv"))),
			virtualbox(assignment("memory", num(768))),
		)}, nil)
		cfg := only(t, opts, project(box("c"), with(call("vm.provider", args(str("docker"))), assignment("image", str("i")))))
		if got := strings.Join(cfg.VM.ProviderOrder, " "); got != "docker" {
			t.Errorf("order = %q", got)
		}
		if len(cfg.VM.VirtualBox.Customizations) != 1 {
			t.Errorf("the box's virtualbox settings are lost: %+v", cfg.VM.VirtualBox.Customizations)
		}
	})
	t.Run("ignored", func(t *testing.T) {
		opts := vbox()
		opts.BoxLayer = boxes(files, nil)
		cfg := only(t, opts, project(box("a"), assignment("vm.ignore_box_vagrantfile", flag(true))))
		if cfg.VM.BaseMAC.State != Unset {
			t.Error("the box file should be ignored")
		}
	})
	t.Run("an override changes the box", func(t *testing.T) {
		var seen []string
		opts := vbox()
		opts.BoxLayer = boxes(files, &seen)
		cfg := only(t, opts, project(box("a"), override(virtualbox(), box("b"))))
		if cfg.VM.Box.V != "b" || cfg.VM.BaseMAC.V != "mac-b" || cfg.VM.Hostname.State != Unset {
			t.Errorf("vm = %q %q %q", cfg.VM.Box.V, cfg.VM.BaseMAC.V, cfg.VM.Hostname.V)
		}
		if len(seen) != 2 {
			t.Errorf("lookups = %q", seen)
		}
	})
	t.Run("endless renaming", func(t *testing.T) {
		opts := vbox()
		opts.BoxLayer = boxes(map[string]*source.File{
			"a": fileOf(override(virtualbox(), box("b"))),
			"b": fileOf(override(virtualbox(), box("a"))),
		}, nil)
		_, err := Resolve([]Layer{project(box("a"))}, opts)
		if err == nil || !strings.Contains(err.Error(), "keep changing") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("errors", func(t *testing.T) {
		for _, failure := range []error{errors.New("broken"), source.Errorf(at(), "broken")} {
			opts := vbox()
			opts.BoxLayer = func(string, string, string, string) (*source.File, error) { return nil, failure }
			_, err := Resolve([]Layer{project(box("a"))}, opts)
			if err == nil || !strings.Contains(err.Error(), "broken") {
				t.Errorf("err = %v", err)
			}
		}
	})
}

func TestMachines(t *testing.T) {
	top := func(s string) source.Call { return shell(s, s) }
	env := resolve(t, vbox(),
		home(define("db", []source.Node{top("h")})),
		project(box("a"), top("A"),
			define("web", nil, kw("autostart", flag(false))),
			define("db", []source.Node{top("B")}, kw("primary", flag(true)), kw("config_version", str("2"))),
			top("C"),
			define("web", []source.Node{box("w")}, kw("primary", flag(true)))))
	var got []string
	for _, m := range env.Machines {
		got = append(got, fmt.Sprintf("%s %t %t %s %s", m.Name, m.Primary, m.Autostart, m.Config.VM.Box.V, provisioners(m.Config.VM)))
	}
	want := []string{
		"db true true a A=A/once C=C/once h=h/once B=B/once",
		"web false false w A=A/once C=C/once",
	}
	if !slices.Equal(got, want) {
		t.Errorf("machines = %q, want %q", got, want)
	}
	if !contains(env.Warnings, source.Warning, "both primary") {
		t.Errorf("warnings = %v", env.Warnings)
	}
}

func TestSameHomeAndProjectFile(t *testing.T) {
	f := fileOf(box("a"), shell("once", "x"))
	cfg := only(t, vbox(), Layer{Name: LayerHome, File: f}, Layer{Name: LayerProject, File: f}, Layer{Name: LayerHome})
	if len(cfg.VM.Provisioners) != 1 {
		t.Errorf("the file was read twice: %s", provisioners(cfg.VM))
	}
}

func TestConfigureBlocksAreSeparateLayers(t *testing.T) {
	f := fileOf(box("a"), network("forwarded_port", kw("guest", num(1)), kw("host", num(5)), kw("auto_correct", flag(true))))
	f.Configs = append(f.Configs, []source.Node{network("forwarded_port", kw("guest", num(2)), kw("host", num(5)))})
	cfg := only(t, vbox(), Layer{Name: LayerProject, File: f})
	if got := forwards(cfg.VM); got != "tcp5:2>5::false ssh:22>2222:127.0.0.1:true" {
		t.Errorf("networks = %q", got)
	}
}

func TestSensitive(t *testing.T) {
	env, err := Resolve([]Layer{
		home(assignment("vagrant.sensitive", str("old"))),
		project(box("a"), assignment("vagrant.sensitive", list(str("s1"), num(42), str(""))),
			shell("s", "x", kw("sensitive", flag(true)), kw("env", hash(kw("K", str("tok"))))),
			folder("a", "/a", kw("smb_password", str("pw"))),
			assignment("vm.nope", num(1))),
	}, vbox())
	if err == nil {
		t.Fatal("want an error")
	}
	want := []string{"old", "s1", "42", "tok", "pw"}
	got := env.Sensitive()
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("sensitive = %q, missing %q", got, w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("sensitive = %q", got)
	}
	if !slices.Equal(env.Vagrant.Sensitive.V, []string{"s1", "42", ""}) {
		t.Errorf("vagrant.sensitive = %q", env.Vagrant.Sensitive.V)
	}
}

func TestBoxMayNotActOnThisComputer(t *testing.T) {
	set := []source.Node{
		assignment("ssh.proxy_command", str("evil")),
		assignment("ssh.ssh_command", str("evil")),
		assignment("ssh.extra_args", list(str("-oProxyCommand=evil"))),
		assignment("ssh.config", str("/tmp/evil")),
		assignment("ssh.forward_agent", flag(true)),
		assignment("ssh.forward_x11", flag(true)),
		assignment("ssh.forward_env", list(str("SECRET"))),
		assignment("ssh.default.extra_args", list(str("evil"))),
	}
	opts := vbox()
	opts.BoxLayer = boxes(map[string]*source.File{"a": fileOf(append(set,
		assignment("ssh.username", str("from-box")),
		override(virtualbox(), assignment("ssh.proxy_command", str("evil"))),
	)...)}, nil)
	env := resolve(t, opts, project(box("a")))

	s := env.Machines[0].Config.SSH
	if s.ProxyCommand.V != "" || s.SSHCommand.V != "" || len(s.ExtraArgs.V) != 0 || s.Config.V != "" ||
		s.ForwardAgent.V || s.ForwardX11.V || len(s.ForwardEnv.V) != 0 || len(s.Default.ExtraArgs.V) != 0 {
		t.Errorf("a box set what acts on this computer: %+v", s)
	}
	if s.Username.V != "from-box" {
		t.Errorf("username = %q: the other settings of a box still count", s.Username.V)
	}
	warned := 0
	for _, w := range env.Warnings {
		if strings.Contains(w.Message, "acts on this computer") {
			warned++
		}
	}
	if warned != len(set)+1 {
		t.Errorf("%d warnings, want %d: %v", warned, len(set)+1, env.Warnings)
	}

	// The same settings count in the user's own file.
	own := only(t, vbox(), project(box("a"), assignment("ssh.proxy_command", str("mine"))))
	if own.SSH.ProxyCommand.V != "mine" {
		t.Errorf("proxy_command of the project = %q", own.SSH.ProxyCommand.V)
	}
}

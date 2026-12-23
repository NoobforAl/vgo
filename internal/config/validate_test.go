package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
)

func TestResolveErrors(t *testing.T) {
	provision := func(kv ...source.Entry) source.Call { return call("vm.provision", args(str("shell")), kv...) }
	tests := []struct {
		name string
		node source.Node
		want string
	}{
		{"unknown vm key", assignment("vm.bx", num(1)), `unknown key "bx" in vm; accepted:`},
		{"unknown ssh key", assignment("ssh.nope", num(1)), `unknown key "nope" in ssh;`},
		{"unknown default key", assignment("ssh.default.forward_agent", flag(true)), `in ssh.default;`},
		{"unknown vagrant key", assignment("vagrant.nope", num(1)), `in vagrant;`},
		{"too deep", assignment("vm.box.name", num(1)), "unknown configuration key"},
		{"unknown namespace", assignment("vmm.box", num(1)), "accepted namespaces are vm, ssh, winrm, rdp, nfs, smb and vagrant"},
		{"empty path", source.Setting{}, "unknown configuration key"},
		{"winssh", assignment("winssh.shell", str("cmd")), "winssh\" namespace is not built"},
		{"windows", assignment("windows.halt_timeout", num(1)), "windows\" namespace is not built"},
		{"unknown winrm key", assignment("winrm.passwd", str("u")), `unknown key "passwd" in winrm; accepted:`},
		{"unknown rdp key", assignment("rdp.host", str("u")), `unknown key "host" in rdp;`},
		{"trigger", call("trigger.before", args(str("up"))), "needs a block or options"},
		{"push strategy", call("push.define", args(str("s"))), `unknown strategy "s"`},
		{"package", assignment("package.name", str("n")), "not implemented yet"},
		{"nfs", assignment("nfs.map_user", num(1)), "accepted: functional, map_gid, map_uid, verify_installed"},
		{"unknown call", call("vm.fly", nil), "unknown configuration key"},
		{"clone", assignment("vm.clone", str("x")), "not implemented yet"},
		{"read only", assignment("vm.box_extra_download_options", list()), "read-only"},
		{"method as setting", assignment("vm.network", str("x")), "not a setting"},
		{"wrong type", assignment("vm.box", num(1)), "vm.box: expected a string, got an integer"},
		{"bool type", assignment("vm.box_check_update", str("yes")), "expected true or false"},
		{"int type", assignment("vm.boot_timeout", str("5")), "expected an integer"},
		{"range type", assignment("vm.usable_port_range", num(1)), "expected a range"},
		{"empty range", assignment("vm.usable_port_range", span(9, 1)), "not be empty"},
		{"network type", network("vpn"), `unknown network type "vpn"`},
		{"network no type", call("vm.network", nil), "needs a network type"},
		{"network option", network("forwarded_port", kw("bridge", str("x"))), `unknown option "bridge"`},
		{"network value", network("forwarded_port", kw("guest", str("web"))), "expected an integer"},
		{"network virtualbox option", network("private_network", kw("virtualbox__nope", num(1))), "unknown option"},
		{"network virtualbox value", network("private_network", kw("virtualbox__adapter", str("x"))), "expected an integer"},
		{"intnet on public", network("public_network", kw("virtualbox__intnet", str("n"))), `unknown option "virtualbox__intnet" for public_network`},
		{"network block", with(network("public_network"), assignment("a", num(1))), "does not take a block"},
		{"folder without host", call("vm.synced_folder", nil), "needs a host path"},
		{"folder option", folder("a", "/a", kw("nope", num(1))), `unknown option "nope"`},
		{"folder type option", folder("a", "/a", kw("sshfs__x", num(1))), "unknown option"},
		{"folder mount options", folder("a", "/a", kw("mount_options", str("x"))), "expected a list"},
		{"folder transient", folder("a", "/a", kw("transient", flag(true))), "not supported"},
		{"provisioner type", call("vm.provision", args(str("magic"))), `unknown provisioner type "magic"`},
		{"provisioner key", provision(kw("inlin", str("x"))), `unknown key "inlin" in shell`},
		{"provisioner run", provision(kw("run", str("sometimes"))), `"once", "always" or "never"`},
		{"provisioner anchor", provision(kw("before", sym("first"))), ":each or :all"},
		{"provisioner block call", with(provision(), call("x", nil)), "only plain settings"},
		{"provisioner type clash", with(call("vm.define", args(str("default"))), shell("a", "1"),
			call("vm.provision", args(str("a")), kw("type", str("file")))), "already a shell provisioner"},
		{"disk size", call("vm.disk", args(sym("disk")), kw("size", str("10"))), "expected a size"},
		{"disk key", call("vm.disk", args(sym("disk")), kw("nope", num(1))), `unknown key "nope" in disk`},
		{"disk option form", call("vm.disk", args(sym("disk")), kw("a__b__c", num(1))), "provider__option"},
		{"cloud_init key", call("vm.cloud_init", nil, kw("nope", num(1))), "in cloud_init"},
		{"virtualbox key", virtualbox(assignment("ram", num(1))), `unknown key "ram" in virtualbox`},
		{"virtualbox memory", virtualbox(assignment("memory", str("lots"))), "positive integer"},
		{"virtualbox method", virtualbox(call("fly", nil)), "unknown virtualbox method"},
		{"customize", virtualbox(call("customize", args(str("x")))), "needs a command list"},
		{"adapter slot", virtualbox(call("network_adapter", args(num(0), sym("nat")))), "slot"},
		{"provider option", call("vm.provider", args(str("virtualbox")), kw("a", num(1))), "takes no options"},
		{"nested override", override(virtualbox(), override(virtualbox(), box("x"))), "cannot have an override"},
		{"define in machine", define("a", []source.Node{define("b", nil)}), "cannot be used inside"},
		{"define option", define("a", nil, kw("nope", num(1))), `unknown option "nope" for vm.define`},
		{"define version", define("a", nil, kw("config_version", str("1"))), "only config_version"},
		{"plugins", assignment("vagrant.plugins", hash(kw("p", hash(kw("nope", num(1)))))), "plugin name"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env, err := Resolve([]Layer{project(box("a"), tc.node)}, vbox())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
			if env == nil {
				t.Error("the environment should be returned with the error")
			}
		})
	}
}

func TestResolveReportsAll(t *testing.T) {
	_, err := Resolve([]Layer{
		project(assignment("vm.a", num(1)), define("x", nil), define("y", nil), assignment("vm.b", num(1))),
		{Name: "other"},
	}, vbox())
	var diags source.Diagnostics
	if !errors.As(err, &diags) || len(diags) != 3 {
		t.Fatalf("want three errors, once each, got %v", err)
	}
	if !strings.HasPrefix(diags[1].String(), "Vagrantfile:") {
		t.Errorf("no position in %q", diags[1])
	}
}

func TestRequirements(t *testing.T) {
	tests := []struct {
		constraints []string
		version     string
		severity    source.Severity
		want        string
	}{
		{[]string{">= 2.0", "< 3"}, "2.4.1", 0, ""},
		{[]string{">= 3"}, "2.4.1", source.Error, "requires Vagrant"},
		{[]string{"nonsense"}, "2.4.1", source.Error, "bad version requirement"},
		{[]string{">= 2"}, "", source.Warning, "was not checked"},
		{[]string{">= 2"}, "junk!", source.Error, "cannot compare"},
	}
	for _, tc := range tests {
		f := fileOf(box("a"))
		f.Requirements = []source.Requirement{{Constraints: tc.constraints, Pos: at()}}
		env, err := Resolve([]Layer{{Name: LayerProject, File: f}}, Options{VagrantVersion: tc.version})
		all := env.Warnings
		if diags, ok := errors.AsType[source.Diagnostics](err); ok {
			all = append(all, diags...)
		}
		if tc.want == "" && len(all) != 0 || tc.want != "" && !contains(all, tc.severity, tc.want) {
			t.Errorf("%q against %q: got %v, want %q", tc.constraints, tc.version, all, tc.want)
		}
	}
}

// root makes a project directory with one file and one directory.
func root(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestValidate(t *testing.T) {
	dir := root(t)
	fp := func(kv ...source.Entry) source.Call { return network("forwarded_port", kv...) }
	disk := func(kind string, kv ...source.Entry) source.Call { return call("vm.disk", args(sym(kind)), kv...) }
	size, name := kw("size", str("1GB")), func(n string) source.Entry { return kw("name", str(n)) }
	cloud := func(kv ...source.Entry) source.Call { return call("vm.cloud_init", args(sym("user_data")), kv...) }
	ct := kw("content_type", str("text/cloud-config"))
	prov := func(kind string, kv ...source.Entry) source.Call { return call("vm.provision", args(str(kind)), kv...) }
	nodes := func(n ...source.Node) []source.Node { return n }

	tests := []struct {
		name  string
		nodes []source.Node
		want  string // empty: no diagnostics at all
	}{
		{"minimal", nil, ""},
		{"box empty", nodes(assignment("vm.box", str(""))), "vm.box must not be empty"},
		{"box null", nodes(assignment("vm.box", null())), "vm.box is required"},
		{"hostname", nodes(assignment("vm.hostname", str("a_b"))), "vm.hostname"},
		{"box_version", nodes(assignment("vm.box_version", str(">= 1, oops"))), "vm.box_version"},
		{"box_version empty", nodes(assignment("vm.box_version", str(""))), ""},
		{"box_version trailing comma", nodes(assignment("vm.box_version", str(">= 1,"))), ""},
		{"ca cert", nodes(assignment("vm.box_download_ca_cert", str("no"))), "box_download_ca_cert"},
		{"ca cert found", nodes(assignment("vm.box_download_ca_cert", str("file"))), ""},
		{"ca path", nodes(assignment("vm.box_download_ca_path", str("file"))), "box_download_ca_path"},
		{"checksum without type", nodes(assignment("vm.box_download_checksum", str("ab"))), "checksum_type is required"},
		{"type without checksum", nodes(assignment("vm.box_download_checksum_type", sym("sha1"))), "checksum is required"},
		{"download options", nodes(assignment("vm.box_download_options", hash(kw("a", flag(true)), kw("b", str("v")), kw("c", flag(false))))), ""},
		{"bad download option", nodes(assignment("vm.box_download_options", hash(kw("a", num(1))))), "must be true or a string"},
		{"hosts modification null", nodes(assignment("vm.allow_hosts_modification", null())), "must be true or false"},
		{"folder types", nodes(assignment("vm.allowed_synced_folder_types", sym("ftp"))), `unknown type "ftp"`},
		{"machine name", nodes(define("a/b", nil)), "must not contain"},

		{"ports missing", nodes(fp(kw("guest", num(80)))), "needs both guest and host"},
		{"port range", nodes(fp(kw("guest", num(80)), kw("host", num(70000)))), "not within 1..65535"},
		{"port twice", nodes(fp(kw("id", str("a")), kw("guest", num(1)), kw("host", num(5))), fp(kw("id", str("b")), kw("guest", num(2)), kw("host", num(5)))), "more than once"},
		{"port on two addresses", nodes(fp(kw("guest", num(1)), kw("host", num(5)), kw("host_ip", str("a"))), fp(kw("guest", num(2)), kw("host", num(5)))), ""},
		{"static without ip", nodes(network("private_network", kw("type", str("static")))), "needs ip"},
		{"ip ends in one", nodes(network("private_network", kw("ip", str("10.0.0.1")))), "ends in 1"},
		{"hostname network", nodes(network("public_network", kw("hostname", flag(true)))), "also needs ip"},
		{"two hostnames", nodes(network("private_network", kw("hostname", flag(true)), kw("ip", str("10.0.0.2"))), network("private_network", kw("hostname", flag(true)), kw("ip", str("10.0.0.3")))), "only one network"},

		{"guest path relative", nodes(folder("dir", "rel")), "must be absolute"},
		{"guest path drive", nodes(folder("dir", "C:/x")), ""},
		{"guest path twice", nodes(folder("dir", "/a", name("one")), folder("dir", "/a", name("two"))), "more than once"},
		{"no guest path", nodes(call("vm.synced_folder", args(str("dir")))), "guest path or a name"},
		{"host path missing", nodes(folder("no", "/a")), "is not a directory"},
		{"host path created", nodes(folder("no", "/a", kw("create", flag(true)))), ""},
		{"host path disabled", nodes(folder("no", "/a", kw("disabled", flag(true)))), ""},
		{"folder type", nodes(folder("dir", "/a", kw("type", str("ftp")))), "unknown synced_folder type"},
		{"nfs owner", nodes(folder("dir", "/a", kw("type", sym("nfs")), kw("owner", str("u")))), "do not support owner"},
		{"nfs owner quiet", nodes(folder("dir", "/a", kw("type", sym("nfs")), kw("owner", str("u")), kw("nfs__quiet", flag(true)))), ""},
		{"nfs udp", nodes(folder("dir", "/a", kw("type", sym("nfs")), kw("nfs_version", num(4)), kw("nfs_udp", flag(true)))), "does not work over UDP"},

		{"two primaries", nodes(disk("disk", name("a"), size, kw("primary", flag(true))), disk("disk", name("b"), size, kw("primary", flag(true)))), "only one disk may be primary"},
		{"primary named", nodes(disk("disk", size, kw("primary", flag(true)))), ""},
		{"disk without name", nodes(disk("disk", size)), "needs a name"},
		{"disk names", nodes(disk("disk", name("a b"), size), disk("disk", name("a_b"), size)), "more than once"},
		{"disk size", nodes(disk("disk", name("a"))), "needs a size"},
		{"disk ext", nodes(disk("disk", name("a"), size, kw("disk_ext", str("VHDX")))), "unknown disk_ext"},
		{"disk type", nodes(disk("tape", name("a"))), "unknown disk type"},
		{"floppy", nodes(disk("floppy", name("a"))), "floppy"},
		{"dvd file", nodes(disk("dvd", name("a"))), "needs a file"},
		{"dvd primary", nodes(disk("dvd", name("a"), kw("file", str("file")), kw("primary", flag(true)))), "cannot be primary"},
		{"disk file twice", nodes(disk("dvd", name("a"), kw("file", str("file"))), disk("dvd", name("b"), kw("file", str("file")))), "used more than once"},
		{"disk file missing", nodes(disk("dvd", name("a"), kw("file", str("no")))), "does not exist"},
		{"disk provider", nodes(disk("disk", name("a"), size, kw("hyperv__x", num(1)), kw("other", hash(kw("y", num(1)))))), "no options for the active provider"},

		{"cloud_init", nodes(cloud(ct, kw("path", str("file")))), ""},
		{"cloud_init block", nodes(with(cloud(), assignment("content_type", str("text/jinja2")), assignment("inline", str("x")))), ""},
		{"cloud_init no content type", nodes(cloud()), "needs a content_type"},
		{"cloud_init content type", nodes(cloud(kw("content_type", str("text/x")))), "unknown cloud_init content_type"},
		{"cloud_init both", nodes(cloud(ct, kw("path", str("file")), kw("inline", str("x")))), "not both"},
		{"cloud_init path", nodes(cloud(ct, kw("path", str("no")))), "does not exist"},
		{"cloud_init type", nodes(call("vm.cloud_init", args(sym("meta")), ct)), "unknown cloud_init type"},

		{"customize event", nodes(virtualbox(call("customize", args(str("later"), list(str("x")))))), "unknown customize event"},
		{"id before import", nodes(virtualbox(call("customize", args(str("pre-import"), list(sym("id")))))), "cannot use :id"},

		{"shell empty", nodes(prov("shell")), "needs inline, path"},
		{"shell reboot", nodes(prov("shell", kw("reboot", flag(true)))), ""},
		{"shell both", nodes(prov("shell", kw("inline", str("x")), kw("path", str("file")))), "not both"},
		{"shell path", nodes(prov("shell", kw("path", str("no")))), "does not exist"},
		{"shell url", nodes(prov("shell", kw("path", str("https://example.com/s.sh")))), ""},
		{"shell interactive", nodes(prov("shell", kw("inline", str("x")), kw("privileged", flag(false)), kw("powershell_elevated_interactive", flag(true)))), "needs privileged"},
		{"file", nodes(prov("file", kw("source", str("dir")), kw("destination", str("d")))), ""},
		{"file empty", nodes(prov("file")), "source is required"},
		{"file destination", nodes(prov("file", kw("source", str("file")))), "destination is required"},
		{"file source", nodes(prov("file", kw("source", str("no")), kw("destination", str("d")))), "does not exist"},
		{"before and after", nodes(shell("a", "1"), shell("b", "2", kw("before", str("a")), kw("after", str("a")))), "both before and after"},
		{"before unknown", nodes(shell("a", "1", kw("before", str("z")))), "does not exist"},
		{"after dependent", nodes(shell("a", "1"), shell("b", "2", kw("after", str("a"))), shell("c", "3", kw("after", str("b")))), "itself has before or after"},
		{"before all", nodes(shell("a", "1", kw("before", sym("all")))), ""},
		{"communicator_required", nodes(shell("a", "1", kw("communicator_required", null()))), "communicator_required"},

		{"key files", nodes(assignment("ssh.private_key_path", list(str("file"), str("no")))), `file "no" does not exist`},
		{"default ssh config", nodes(assignment("ssh.default.config", str("no"))), "ssh.default.config"},
		{"timeout", nodes(assignment("ssh.connect_timeout", num(0))), "at least 1"},
		{"retries", nodes(assignment("ssh.connect_retries", num(-1))), "connect_retries"},
		{"delay", nodes(assignment("ssh.connect_retry_delay", source.Value{Kind: source.Float, Float: -0.5})), "connect_retry_delay"},
		{"key type", nodes(assignment("ssh.key_type", sym("dsa"))), "not supported"},
		{"paranoid", nodes(assignment("ssh.paranoid", flag(true))), "deprecated"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opts := vbox()
			opts.Root = dir
			// The implicit folder shares the project root, which exists.
			env := resolve(t, opts, project(append(nodes(box("a")), tc.nodes...)...))
			got := env.Validate()
			switch {
			case tc.want == "" && len(got) != 0:
				t.Errorf("got %v, want nothing", got)
			case tc.want != "" && !strings.Contains(got.Error(), tc.want):
				t.Errorf("got %q, want %q", got.Error(), tc.want)
			}
			for _, d := range got {
				if d.Machine == "" || d.Pos.File == "" {
					t.Errorf("diagnostic without machine or position: %q", d)
				}
			}
		})
	}
}

func TestValidateProvider(t *testing.T) {
	bad := virtualbox(call("customize", args(str("later"), list(str("x")))))
	opts := vbox()
	opts.Root = root(t)
	env := resolve(t, opts, project(box("a"), bad))
	env.IgnoreProvider = true
	if got := env.Validate(); got.HasErrors() || !contains(got, source.Warning, "not validated") {
		t.Errorf("ignored: %v", got)
	}

	docker := resolve(t, Options{Provider: "docker", Root: opts.Root}, project(bad,
		with(call("vm.provider", args(str("docker"))), assignment("image", str("alpine")))))
	if got := docker.Validate(); len(got) != 0 {
		t.Errorf("docker needs no box and checks no virtualbox settings: %v", got)
	}

	hyperv := resolve(t, Options{Provider: "hyperv", Root: opts.Root}, project(box("a"),
		call("vm.disk", nil, kw("name", str("d")), kw("size", num(5)), kw("hyperv", hash(kw("BlockSizeBytes", str("1MB")))))))
	if got := hyperv.Validate(); len(got) != 0 {
		t.Errorf("hyperv: %v", got)
	}
}

func TestExpandHome(t *testing.T) {
	dir := root(t)
	for _, variable := range []string{"HOME", "USERPROFILE"} {
		opts := Options{Root: t.TempDir(), LookupEnv: func(name string) (string, bool) { return dir, name == variable }}
		env := resolve(t, opts, project(box("a"), assignment("ssh.config", str("~/file")),
			folder(".", "/vagrant", kw("disabled", flag(true)))))
		if got := env.Validate(); len(got) != 0 {
			t.Errorf("%s: %v", variable, got)
		}
	}
}

func TestLoneValue(t *testing.T) {
	var v Value[int]
	if got, ok := v.Get(); ok || got != 0 || v.Or(3) != 3 {
		t.Errorf("zero value = %d %t", got, ok)
	}
}

// Only an error about a missing feature of Vagrant is marked as one.
func TestNotImplementedIsMarked(t *testing.T) {
	for _, tt := range []struct {
		node source.Node
		want bool
	}{
		{assignment("vm.clone", str("x")), true},
		{assignment("winssh.shell", str("x")), true},
		{assignment("solaris.halt_timeout", num(1)), true},
		{assignment("vm.colour", str("x")), false},
	} {
		_, err := Resolve([]Layer{project(tt.node)}, Options{})
		diags, ok := errors.AsType[source.Diagnostics](err)
		if !ok || diags.NotImplemented() != tt.want {
			t.Errorf("%v: %v, want marked = %t", tt.node, err, tt.want)
		}
	}
}

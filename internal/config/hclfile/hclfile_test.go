package hclfile

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// example is the file in section 6 of docs/ARCHITECTURE.md.
const example = `vagrant {
  required_version = ">= 2.4"
}

vm {
  box      = "local/alpine"
  hostname = "web"

  network "forwarded_port" {
    guest = 80
    host  = 8080
  }

  synced_folder "." {
    target   = "/vagrant"
    disabled = true
  }

  provider "virtualbox" {
    memory = 512
    cpus   = 1
  }

  provision "shell" "setup" {
    inline = "echo ready"
  }
}

machine "db" {
  primary = true

  vm {
    box = "local/alpine"
  }
}
`

const exampleDump = `vm.box = "local/alpine"
vm.hostname = "web"
vm.network("forwarded_port", guest: 80, host: 8080)
vm.synced_folder(".", "/vagrant", disabled: true)
vm.provider("virtualbox") {
  memory = 512
  cpus = 1
}
vm.provision("setup", type: "shell", inline: "echo ready")
vm.define("db", primary: true) {
  vm.box = "local/alpine"
}
`

func TestArchitectureExample(t *testing.T) {
	for name, src := range map[string]string{
		"lf":   example,
		"crlf": strings.ReplaceAll(example, "\n", "\r\n"),
		"bom":  "\xef\xbb\xbf" + example,
	} {
		t.Run(name, func(t *testing.T) {
			f := parse(t, src)
			if got := dumpFile(f); got != exampleDump {
				t.Errorf("got:\n%s\nwant:\n%s", got, exampleDump)
			}
			want := []source.Requirement{{
				Constraints: []string{">= 2.4"},
				Pos:         source.Pos{File: "Vagrantfile.hcl", Line: 2, Column: 3},
			}}
			if fmt.Sprint(f.Requirements) != fmt.Sprint(want) {
				t.Errorf("requirements = %v, want %v", f.Requirements, want)
			}
			if f.Path != "Vagrantfile.hcl" || len(f.Warnings) != 0 || len(f.Includes) != 0 {
				t.Errorf("path %q, warnings %v, includes %v", f.Path, f.Warnings, f.Includes)
			}
		})
	}
}

func TestPositions(t *testing.T) {
	f := parse(t, example)
	nodes := f.Configs[0]
	at := func(line, column int) source.Pos {
		return source.Pos{File: "Vagrantfile.hcl", Line: line, Column: column}
	}
	setting := nodes[0].(source.Setting)
	network := nodes[2].(source.Call)
	for _, c := range []struct {
		name      string
		got, want source.Pos
	}{
		{"setting", setting.Pos, at(6, 3)},
		{"value", setting.Value.Pos, at(6, 14)},
		{"call", network.Pos, at(9, 3)},
		{"argument", network.Args[0].Pos, at(9, 11)},
		{"keyword", network.Kwargs[1].Pos, at(11, 5)},
		{"keyword value", network.Kwargs[1].Value.Pos, at(11, 13)},
	} {
		if c.got != c.want {
			t.Errorf("%s at %v, want %v", c.name, c.got, c.want)
		}
	}
}

func TestShapes(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"empty file", "", ""},
		{"comments only", "# a\n// b\n/* c */\n", ""},
		{
			"order of attributes and blocks",
			"z = 1\nssh {\n  default {\n    username = \"x\"\n  }\n  port = 2\n}\na = 2\n",
			"z = 1\nssh.default.username = \"x\"\nssh.port = 2\na = 2\n",
		},
		{
			"values",
			`a = [1, -2, 2.5, 3.0, -(4), true, false, null, "s", []]
b = { z = 1, "a b" = {}, 3 = 4, true = 5 }
c = { a = 1, b = 2, "a" = 3 }
d = -9223372036854775808
e = "$${HOME} %%{x}"
`,
			`a = [1, -2, 2.5, 3, -4, true, false, null, "s", []]
b = {z: 1, a b: {}, 3: 4, true: 5}
c = {a: 3, b: 2}
d = -9223372036854775808
e = "${HOME} %{x}"
`,
		},
		{"heredoc", "a = <<-E\n  one\n    two\n  E\n", "a = \"one\\n  two\\n\"\n"},
		{
			"provision without a name",
			`vm {
  provision "shell" {
    inline = "x"
  }
  provision "setup" {
    type = "shell"
  }
}`,
			"vm.provision(\"shell\", inline: \"x\")\nvm.provision(\"setup\", type: \"shell\")\n",
		},
		{
			"provisioner blocks",
			`vm {
  provision "docker" {
    run "web" {
      image = "nginx"
    }
  }
}`,
			"vm.provision(\"docker\") {\n  run(\"web\", image: \"nginx\")\n}\n",
		},
		{
			"synced folder without a target",
			"vm {\n  synced_folder \"h\" {}\n}",
			"vm.synced_folder(\"h\")\n",
		},
		{
			"disk and cloud_init",
			`vm {
  disk "disk" {
    size = "10GB"
  }
  cloud_init "user_data" {
    path = "x"
  }
  cloud_init {}
}`,
			"vm.disk(\"disk\", size: \"10GB\")\nvm.cloud_init(\"user_data\", path: \"x\")\nvm.cloud_init()\n",
		},
		{
			"provider with override",
			`vm {
  provider "virtualbox" {
    customize {
      command = ["modifyvm", ":id"]
    }
    customize {
      command = ["x"]
      event   = "pre-boot"
    }
    network_adapter "2" {
      type  = "nat"
      extra = 1
    }
    override {
      vm {
        box = "o"
        network "private_network" {}
      }
    }
    gui = true
  }
}`,
			`vm.provider("virtualbox") {
  customize(["modifyvm", :id])
  customize("pre-boot", ["x"])
  network_adapter(2, "nat", extra: 1)
  gui = true
} override {
  vm.box = "o"
  vm.network("private_network")
}
`,
		},
		{
			"empty override",
			"vm {\n  provider \"hyperv\" {\n    override {}\n  }\n}",
			"vm.provider(\"hyperv\") {\n} override {\n}\n",
		},
		{
			"unknown provider",
			`vm {
  provider "vmware_desktop" {
    vmx = { memsize = var.x }
    override {}
    override {}
  }
}`,
			"vm.provider(\"vmware_desktop\") skipped\n",
		},
		{
			"machine",
			`machine "a" {
  autostart = false
  odd       = 1
  vm {
    provider "docker" {
      image = "x"
    }
  }
}
machine "b" {}`,
			`vm.define("a", autostart: false, odd: 1) {
  vm.provider("docker") {
    image = "x"
  }
}
vm.define("b") {
}
`,
		},
		{
			"trigger",
			`trigger {
  before "up" "halt" {
    info = "x"
    run {
      inline = "y"
      env {
        A = "1"
      }
    }
  }
  after "all" {
    run_remote = { path = "p" }
  }
}`,
			`trigger.before("up", "halt", info: "x", run: {inline: "y", env: {A: "1"}})
trigger.after("all", run_remote: {path: "p"})
`,
		},
		{
			"push",
			`push "staging" {
  strategy = "ftp"
  host     = "h"
}
push {
  define "local-exec" {}
}`,
			`push.define("staging", strategy: "ftp") {
  host = "h"
}
push.define("local-exec") {
}
`,
		},
		{
			"unknown things are passed on",
			`nope "a" "b" {
  k = 1
  inner {
    x = 2
  }
}
vm {
  nope {
    y = 3
  }
}`,
			"nope(\"a\", \"b\", k: 1) {\n  inner.x = 2\n}\nvm.nope.y = 3\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := dumpFile(parse(t, tt.src)); got != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

func TestRequirements(t *testing.T) {
	f := parse(t, `vagrant {
  required_version = ">= 2.0, < 3"
}
vagrant {
  required_version = ["~> 2.4", "!= 2.4.1"]
  host             = "linux"
}`)
	var got []string
	for _, r := range f.Requirements {
		got = append(got, strings.Join(r.Constraints, "|"))
	}
	if want := ">= 2.0|< 3 ~> 2.4|!= 2.4.1"; strings.Join(got, " ") != want {
		t.Errorf("constraints = %q, want %q", strings.Join(got, " "), want)
	}
	if got := dumpFile(f); got != "vagrant.host = \"linux\"\n" {
		t.Errorf("settings = %q", got)
	}
}

func TestEmptyBlockWarns(t *testing.T) {
	f := parse(t, "vm {\n  nope {}\n}\n")
	want := `Vagrantfile.hcl:2:3: the empty block "vm.nope" has no effect`
	if len(f.Warnings) != 1 || f.Warnings[0].Severity != source.Warning || f.Warnings[0].String() != want {
		t.Errorf("warnings = %v, want %q", f.Warnings, want)
	}
}

func TestErrors(t *testing.T) {
	deep := strings.Repeat("[", 100000)
	tests := []struct {
		name, src string
		line      int
		want      string
	}{
		{"syntax", "vm {\n  box = \n}", 2, "Invalid expression"},
		{"unclosed", "vm {", 1, "Unclosed configuration block"},
		{"repeated attribute", "a = 1\na = 2", 2, "redefined"},
		{"variable", "a = alpine", 1, "variables are not supported"},
		{"function", `a = file("x")`, 1, "functions are not supported"},
		{"operator", "a = 1 + 2", 1, "expressions are not supported"},
		{"conditional", `a = true ? 1 : 2`, 1, "expressions are not supported"},
		{"for", `a = [for x in [1] : x]`, 1, "expressions are not supported"},
		{"negated string", `a = -"1"`, 1, "expressions are not supported"},
		{"not", `a = !true`, 1, "expressions are not supported"},
		{"interpolation", `a = "x ${HOME}"`, 1, "interpolation is not supported"},
		{"bare interpolation", `a = "${HOME}"`, 1, "interpolation is not supported"},
		{"heredoc interpolation", "a = <<E\n${HOME}\nE\n", 2, "interpolation is not supported"},
		{"directive", `a = "%{if true}x%{endif}"`, 1, "not supported"},
		{"variable key", `a = { (x) = 1 }`, 1, "variables are not supported"},
		{"null key", `a = { null = 1, (null) = 2 }`, 1, "object key"},
		{"big integer", "a = 9223372036854775808", 1, "out of range"},
		{"huge number", "a = 1e1000000000", 1, "out of range"},
		{"big float", "a = -1.5e400", 1, "out of range"},
		{"tiny float", "a = 1e-400", 1, "out of range"},
		{"deep lists", "a = " + deep, 1, "too deeply nested"},
		{"deep after stray closers", strings.Repeat("]", 100) + "a = " + deep, 1, "too deeply nested"},
		{"mismatched closers", "a = " + strings.Repeat("[}", 100000), 1, "too deeply nested"},
		{"many minus", "a = " + strings.Repeat("-", 100000) + "1", 1, "too deeply nested"},
		{"many conditionals", "a = " + strings.Repeat("b ? ", 100000) + "1", 1, "too many operators"},
		{"many splats", "a = b" + strings.Repeat("[*]", 100000), 1, "too many operators"},
		{"network labels", "vm {\n  network {}\n}", 2, `block "network" takes 1 label, found 0`},
		{"disk labels", "vm {\n  disk \"a\" \"b\" {}\n}", 2, `block "disk" takes 1 label, found 2`},
		{"cloud_init labels", "vm {\n  cloud_init \"a\" \"b\" {}\n}", 2, "takes 0 to 1 labels"},
		{"synced_folder labels", "vm {\n  synced_folder \"a\" \"b\" {}\n}", 2, "takes 1 label"},
		{"provider labels", "vm {\n  provider {}\n}", 2, "takes 1 label"},
		{"provision labels", "vm {\n  provision {}\n}", 2, "takes 1 to 2 labels"},
		{"provision type twice", "vm {\n  provision \"shell\" \"a\" {\n    type = \"file\"\n  }\n}", 3, "already given"},
		{"machine labels", "machine {}", 1, "takes 1 label"},
		{"trigger labels", "trigger \"a\" {}", 1, "takes no labels"},
		{"before labels", "trigger {\n  before {}\n}", 2, "takes at least 1 label"},
		{"push labels", "push \"a\" \"b\" {}", 1, "takes 1 label"},
		{"run labels", "trigger {\n  before \"up\" {\n    run \"a\" {}\n  }\n}", 3, "takes no labels"},
		{"run twice", "trigger {\n  before \"up\" {\n    run = {}\n    run {}\n  }\n}", 4, "set twice"},
		{"run key twice", "trigger {\n  before \"up\" {\n    run {\n      a {}\n      a {}\n    }\n  }\n}", 5, "set twice"},
		{"override labels", "vm {\n  provider \"docker\" {\n    override \"a\" {}\n  }\n}", 3, "takes no labels"},
		{"two overrides", "vm {\n  provider \"docker\" {\n    override {}\n    override {}\n  }\n}", 4, "one override"},
		{"customize labels", "vm {\n  provider \"docker\" {\n    customize \"a\" {}\n  }\n}", 3, "takes no labels"},
		{"customize command", "vm {\n  provider \"docker\" {\n    customize {}\n  }\n}", 3, "needs a command"},
		{"adapter labels", "vm {\n  provider \"docker\" {\n    network_adapter {}\n  }\n}", 3, "takes 1 label"},
		{"adapter slot", "vm {\n  provider \"docker\" {\n    network_adapter \"x\" {}\n  }\n}", 3, "slot number"},
		{"adapter type", "vm {\n  provider \"docker\" {\n    network_adapter \"1\" {}\n  }\n}", 3, "needs a type"},
		{"version type", "vagrant {\n  required_version = 2\n}", 2, "must be a string"},
		{"version empty", "vagrant {\n  required_version = []\n}", 2, "must be a string"},
		{"version in machine", "machine \"a\" {\n  vagrant {\n    required_version = \"2\"\n  }\n}", 3, "top of the file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := Parse("Vagrantfile.hcl", []byte(tt.src))
			if f != nil {
				t.Fatalf("file returned with %v", err)
			}
			diags, ok := errors.AsType[source.Diagnostics](err)
			if !ok || !diags.HasErrors() {
				t.Fatalf("error is %T: %v", err, err)
			}
			d := diags[0]
			if d.Pos.File != "Vagrantfile.hcl" || d.Pos.Line != tt.line || d.Pos.Column == 0 {
				t.Errorf("at %v, want line %d", d.Pos, tt.line)
			}
			if !strings.Contains(d.Message, tt.want) || strings.Contains(d.Message, "\n") {
				t.Errorf("message %q does not contain %q", d.Message, tt.want)
			}
		})
	}
}

func TestAllErrorsAreReported(t *testing.T) {
	_, err := Parse("Vagrantfile.hcl", []byte("a = x\nvm {\n  network {}\n  nope {}\n}\n"))
	diags, ok := errors.AsType[source.Diagnostics](err)
	if !ok || len(diags) != 3 {
		t.Fatalf("diagnostics = %v", err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(example))
	f.Add([]byte("vm {\n  provider \"virtualbox\" {\n    customize {\n      command = [\":id\"]\n    }\n    override {}\n  }\n}"))
	f.Add([]byte("trigger {\n  before \"up\" {\n    run {}\n  }\n}\npush \"a\" {}\na = <<-E\n ${x} %{if y}z%{endif}\n E\n"))
	f.Add([]byte("a = { b = [-1, 1e99, (\"c\"), d.e[*].f, g(h...), !i ? j : k] }"))
	f.Fuzz(func(t *testing.T, src []byte) {
		file, err := Parse("f.hcl", src)
		if err != nil {
			if diags, ok := errors.AsType[source.Diagnostics](err); !ok || !diags.HasErrors() || file != nil {
				t.Fatalf("bad error %T: %v", err, err)
			}
			return
		}
		if len(file.Configs) != 1 {
			t.Fatalf("%d config lists", len(file.Configs))
		}
		dumpFile(file)
	})
}

func parse(t *testing.T, src string) *source.File {
	t.Helper()
	f, err := Parse("Vagrantfile.hcl", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Configs) != 1 {
		t.Fatalf("%d config lists", len(f.Configs))
	}
	return f
}

// dumpFile writes the nodes of a file in a compact form.
func dumpFile(f *source.File) string {
	var b strings.Builder
	dumpNodes(&b, f.Configs[0], "")
	return b.String()
}

func dumpNodes(b *strings.Builder, nodes []source.Node, indent string) {
	for _, n := range nodes {
		switch n := n.(type) {
		case source.Setting:
			fmt.Fprintf(b, "%s%s = %s\n", indent, strings.Join(n.Path, "."), dumpValue(n.Value))
		case source.Call:
			var args []string
			for _, a := range n.Args {
				args = append(args, dumpValue(a))
			}
			args = append(args, dumpEntries(n.Kwargs)...)
			fmt.Fprintf(b, "%s%s(%s)", indent, strings.Join(n.Path, "."), strings.Join(args, ", "))
			switch {
			case n.Block == nil:
			case n.Block.Skipped:
				b.WriteString(" skipped")
			default:
				b.WriteString(" {\n")
				dumpNodes(b, n.Block.Body, indent+"  ")
				b.WriteString(indent + "}")
				if n.Block.HasOverride {
					b.WriteString(" override {\n")
					dumpNodes(b, n.Block.Override, indent+"  ")
					b.WriteString(indent + "}")
				}
			}
			b.WriteString("\n")
		}
	}
}

func dumpEntries(entries []source.Entry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Key+": "+dumpValue(e.Value))
	}
	return out
}

func dumpValue(v source.Value) string {
	switch v.Kind {
	case source.Null:
		return "null"
	case source.Bool:
		return strconv.FormatBool(v.Bool)
	case source.Int:
		return strconv.FormatInt(v.Int, 10)
	case source.Float:
		return strconv.FormatFloat(v.Float, 'g', -1, 64)
	case source.String:
		return strconv.Quote(v.Str)
	case source.Symbol:
		return ":" + v.Str
	case source.List:
		var out []string
		for _, x := range v.List {
			out = append(out, dumpValue(x))
		}
		return "[" + strings.Join(out, ", ") + "]"
	case source.Map:
		return "{" + strings.Join(dumpEntries(v.Map), ", ") + "}"
	default:
		return fmt.Sprintf("kind(%d)", v.Kind)
	}
}

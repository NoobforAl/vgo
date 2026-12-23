// SPDX-License-Identifier: MIT

package rubyfile

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// render writes a value in a short form that tests can compare.
func render(v source.Value) string {
	switch v.Kind {
	case source.Null:
		return "nil"
	case source.Bool:
		return strconv.FormatBool(v.Bool)
	case source.Int:
		return strconv.FormatInt(v.Int, 10)
	case source.Float:
		return "f" + strconv.FormatFloat(v.Float, 'g', -1, 64)
	case source.String:
		return strconv.Quote(v.Str)
	case source.Symbol:
		return ":" + v.Str
	case source.List:
		items := make([]string, len(v.List))
		for i, x := range v.List {
			items[i] = render(x)
		}
		return "[" + strings.Join(items, " ") + "]"
	case source.Map:
		return "{" + renderEntries(v.Map) + "}"
	case source.Range:
		return fmt.Sprintf("%d..%d", v.Lo, v.Hi)
	}
	return "invalid"
}

func renderEntries(entries []source.Entry) string {
	items := make([]string, len(entries))
	for i, e := range entries {
		items[i] = e.Key + "=" + render(e.Value)
	}
	return strings.Join(items, " ")
}

// dump writes one line per node, indenting blocks.
func dump(b *strings.Builder, indent string, nodes []source.Node) {
	for _, n := range nodes {
		switch n := n.(type) {
		case source.Setting:
			fmt.Fprintf(b, "%s%d %s = %s\n", indent, n.Pos.Line, strings.Join(n.Path, "."), render(n.Value))
		case source.Call:
			fmt.Fprintf(b, "%s%d %s", indent, n.Pos.Line, strings.Join(n.Path, "."))
			for _, a := range n.Args {
				b.WriteString(" " + render(a))
			}
			if len(n.Kwargs) > 0 {
				b.WriteString(" | " + renderEntries(n.Kwargs))
			}
			b.WriteByte('\n')
			if n.Block == nil {
				continue
			}
			if n.Block.Skipped {
				b.WriteString(indent + "  skipped\n")
			}
			dump(b, indent+"  ", n.Block.Body)
			if n.Block.HasOverride {
				b.WriteString(indent + " override\n")
				dump(b, indent+"  ", n.Block.Override)
			}
		}
	}
}

func dumpFile(f *source.File) string {
	var b strings.Builder
	for _, r := range f.Requirements {
		fmt.Fprintf(&b, "%d require %q\n", r.Pos.Line, r.Constraints)
	}
	for _, c := range f.Configs {
		b.WriteString("config\n")
		dump(&b, "  ", c)
	}
	return b.String()
}

func configure(body string) string {
	return "Vagrant.configure(\"2\") do |config|\n" + body + "\nend\n"
}

func TestParse(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{"empty file", "", ""},
		{"comments only", "# -*- mode: ruby -*-\n# vi: set ft=ruby :\n\n=begin\nif x\n=end\n", ""},
		{"empty configure", `Vagrant.configure("2") do |config| end`, "config\n"},
		{
			"several configure blocks",
			"Vagrant.configure(\"2\") do |a|\n  a.vm.box = 'x'\nend\nVagrant.configure 2 do |b| b.vm.box = 'y' end\nVagrant.configure('2') { |c| c.vm.box = 'z' }\n",
			"config\n  2 vm.box = \"x\"\nconfig\n  4 vm.box = \"y\"\nconfig\n  5 vm.box = \"z\"\n",
		},
		{
			"requirements",
			"Vagrant.require_version \">= 2.0\", \"< 3\"\nVagrant.require_version(\n  '>= 2.1',\n)\n",
			"1 require [\">= 2.0\" \"< 3\"]\n2 require [\">= 2.1\"]\n",
		},
		{
			"literals",
			configure(`config.a = [1, -2, 1_000, 0x1F, 010, 2.5, -1.5e2, true, false, nil, :sym, :"a::b", 'q\'\n', "t\t\u00e9\x41\#{x}"]`),
			"config\n  2 a = [1 -2 1000 31 8 f2.5 f-150 true false nil :sym :a::b \"q'\\\\n\" \"t\\té" + "A#{x}\"]\n",
		},
		{
			"hashes and ranges",
			configure("config.a = {b: 1, \"c\" => 2, :d => {}, \"e-f\": [],}\nconfig.vm.usable_port_range = 8000..8999\nconfig.b = (1...5)"),
			"config\n  2 a = {b=1 c=2 d={} e-f=[]}\n  3 vm.usable_port_range = 8000..8999\n  4 b = 1..4\n",
		},
		{
			"multi-line",
			configure("config.vm.network \"forwarded_port\",\n  guest: 80,\n  host:\n    8080\nconfig.vm.network(\n  :private_network,\n  :ip => \"10.0.0.2\",\n)\nconfig.a = [\n  1,\n  2,\n]\nconfig.b =\n  {\n    x: 1\n  }\nconfig.vm\n  # comment\n  .box = \"y\"\nconfig.c = 1; config.d = 2\nconfig.vm.synced_folder \"a\", \"/b\", \\\n  disabled: true"),
			"config\n  2 vm.network \"forwarded_port\" | guest=80 host=8080\n  6 vm.network :private_network | ip=\"10.0.0.2\"\n  10 a = [1 2]\n  14 b = {x=1}\n  18 vm.box = \"y\"\n  21 c = 1\n  21 d = 2\n  22 vm.synced_folder \"a\" \"/b\" | disabled=true\n",
		},
		{
			"ssh default",
			configure(`config.ssh.default.username = "x"`),
			"config\n  2 ssh.default.username = \"x\"\n",
		},
		{
			"define",
			configure("config.vm.define \"a\" do |m| m.vm.box = \"x\" end\nconfig.vm.define :db, primary: true do |db|\n  db.vm.box = \"y\"\nend\nconfig.vm.define(\"c\") { |c| c.vm.box = \"z\" }\nconfig.vm.define \"d\""),
			"config\n  2 vm.define \"a\"\n    2 vm.box = \"x\"\n  3 vm.define :db | primary=true\n    4 vm.box = \"y\"\n  6 vm.define \"c\"\n    6 vm.box = \"z\"\n  7 vm.define \"d\"\n",
		},
		{
			"provider",
			configure("config.vm.provider \"virtualbox\" do |v, override|\n  v.memory = 1\n  v.customize [\"modifyvm\", :id, \"--x\", \"1\"]\n  v.customize \"pre-boot\", []\n  v.network_adapter 2, \"nat\", k: 1\n  override.vm.box = \"o\"\nend\nconfig.vm.provider :hyperv do |h|\n  h.cpus = 2\nend\nconfig.vm.provider \"docker\""),
			"config\n  2 vm.provider \"virtualbox\"\n    3 memory = 1\n    4 customize [\"modifyvm\" :id \"--x\" \"1\"]\n    5 customize \"pre-boot\" []\n    6 network_adapter 2 \"nat\" | k=1\n   override\n    7 vm.box = \"o\"\n  9 vm.provider :hyperv\n    10 cpus = 2\n  12 vm.provider \"docker\"\n",
		},
		{
			"other blocks",
			configure("config.vm.provision \"shell\" do |s|\n  s.inline = \"x\"\nend\nconfig.vm.disk :disk, size: \"10GB\"\nconfig.vm.cloud_init :user_data do |c| c.path = \"p\" end\nconfig.trigger.before :up, :destroy do |t|\n  t.run = {inline: \"a\"}\nend\nconfig.trigger.after([:up]) { |t| }\nconfig.push.define \"n\", strategy: \"ftp\" do |p|\n  p.include \"a\"\nend"),
			"", // checked below
		},
		{
			"block methods",
			configure("config.vm.provision \"docker\" do |d|\n  d.build_image \"/a\", args: \"-t x\"\n  d.pull_images \"a\", \"b\"\n  d.run \"r\", image: \"i\"\n  d.post_install_provision \"shell\", inline: \"x\"\n  d.add_recipe(\"r\")\nend"),
			"config\n  2 vm.provision \"docker\"\n    3 build_image \"/a\" | args=\"-t x\"\n    4 pull_images \"a\" \"b\"\n    5 run \"r\" | image=\"i\"\n    6 post_install_provision \"shell\" | inline=\"x\"\n    7 add_recipe \"r\"\n",
		},
		{
			"globals",
			"$n = 2\n$a = {k: [$n]}\n" + configure("config.a = $a\nconfig.vm.provision \"shell\", inline: $n"),
			"config\n  4 a = {k=[2]}\n  5 vm.provision \"shell\" | inline=2\n",
		},
		{
			"constants",
			"VAGRANTFILE_API_VERSION = \"2\"\nN = 3\nVagrant.configure(VAGRANTFILE_API_VERSION) do |config|\n  config.a = [N, (1..N)]\nend\nVagrant.configure VAGRANTFILE_API_VERSION do |c|\nend\n",
			"config\n  4 a = [3 1..3]\nconfig\n",
		},
		{
			"squiggly heredoc",
			"$s = <<~SCRIPT\n    a\n      b \\\n  c\n\n    #\\{x}\n  SCRIPT\n" + configure("config.a = $s"),
			"config\n  9 a = \"a\\n  b   c\\n\\n#{x}\\n\"\n",
		},
		{
			"dash, plain and quoted heredocs",
			configure("config.vm.provision \"shell\", inline: <<-A, args: [<<B, <<~'C']\n    x\n    A\ny\nB\n  #{z} \\n\n  C\nconfig.b = 1"),
			"config\n  2 vm.provision \"shell\" | inline=\"    x\\n\" args=[\"y\\n\" \"#{z} \\\\n\\n\"]\n  9 b = 1\n",
		},
		{
			"unknown provider is skipped",
			configure("config.vm.provider \"vmware_desktop\" do |v|\n  v.vmx[\"memsize\"] = \"1024\"\n  v.gui = true if ENV['X']\n  [1].each do |i| puts \"#{i} end\" end\n  while x do y end\n  case z\n  when /end/ then %w[end] ; <<~E\n    end\n  E\n  end\n  x = if a then b else c end\n  def f(a) = a.end\n  begin; rescue; end\n  h = { end: :end }\nend\nconfig.vm.box = \"after\"\nconfig.vm.provider(:parallels) { |l| l.x = {a: \"}\"} }"),
			"config\n  2 vm.provider \"vmware_desktop\"\n    skipped\n  17 vm.box = \"after\"\n  18 vm.provider :parallels\n    skipped\n",
		},
		{
			"CRLF and BOM",
			"\ufeffVagrant.configure(\"2\") do |config|\r\n  config.a = <<~E\r\n    x\r\n  E\r\nend\r\n",
			"config\n  2 a = \"x\\n\"\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := Parse("Vagrantfile", []byte(tt.src))
			if err != nil {
				t.Fatalf("Parse: %v\n%s", err, tt.src)
			}
			got := dumpFile(f)
			if tt.want == "" && got != "" {
				if len(f.Configs) > 0 {
					t.Logf("dump:\n%s", got)
				}
				return
			}
			if got != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

func TestOtherBlocks(t *testing.T) {
	f, err := Parse("Vagrantfile", []byte(configure("config.trigger.before :up, :destroy do |t|\n  t.run = {inline: \"a\"}\nend\nconfig.trigger.after([:up]) { |t| }\nconfig.push.define \"n\", strategy: \"ftp\" do |p|\n  p.include \"a\"\nend\nconfig.vm.cloud_init :user_data do |c| c.path = \"p\" end")))
	if err != nil {
		t.Fatal(err)
	}
	want := "config\n  2 trigger.before :up :destroy\n    3 run = {inline=\"a\"}\n  5 trigger.after [:up]\n  6 push.define \"n\" | strategy=\"ftp\"\n    7 include \"a\"\n  9 vm.cloud_init :user_data\n    9 path = \"p\"\n"
	if got := dumpFile(f); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name string
		src  string
		line int
		want string
	}{
		// The examples of inventory section 7.
		{"loop with interpolation", configure("(1..3).each do |i|\n  config.vm.define \"node-#{i}\" do |node| end\nend"), 2, "loop (.each)"},
		{"interpolation", configure("config.vm.define \"node-#{i}\" do |node| end"), 2, "string interpolation"},
		{"constant", "N = 3\nN = 4\n", 2, "reassigning the constant N"},
		{"constant in a block", configure("N = 3"), 2, "inside a block"},
		{"constant before set", configure("config.a = N") + "N = 3\n", 2, "constant N"},
		{"Ruby constant", "ENV = 1\n", 1, "Ruby constant ENV"},
		{"constant version 1", "V = \"1\"\nVagrant.configure(V) do |c|\nend\n", 2, "version 1"},
		{"conditional", configure("if machine_id == N\nend"), 2, "conditional (if)"},
		{"version?", configure("if Vagrant.version?(\">= 2.3.0\")\nend"), 2, "conditional (if)"},
		{"modifier if", configure("config.vm.provider \"virtualbox\" do |v|\n  v.linked_clone = true if Gem::Version.new(Vagrant::VERSION) >= Gem::Version.new('1.8.0')\nend"), 3, "modifier if"},
		{"ENV", configure("config.vagrant.sensitive = [\"MySecretPassword\", ENV[\"MY_TOKEN\"]]"), 2, "ENV"},
		{"File", configure("config.vm.provision \"chef_apply\" do |chef|\n  chef.recipe = File.read(\"/path/to/my/recipe.rb\")\nend"), 3, "File"},
		{"ruby trigger", configure("config.trigger.after :up do |trigger|\n  trigger.ruby do |env,machine| end\nend"), 3, "Ruby trigger"},
		{"ruby proc", configure("config.trigger.after :up do |t|\n  t.ruby = 1\n  t.info = {ruby: proc{|env,machine| puts `x #{machine.id}`}}\nend"), 4, "proc"},

		{"loop for", configure("for i in 1..3\nend"), 2, "loop (for)"},
		{"loop times", configure("3.times do |i|\nend"), 2, "loop (.times)"},
		{"loop on a local", configure("nodes.each do |n|\nend"), 2, "loop (.each)"},
		{"loop on a setting", configure("config.vm.box.each do |n|\nend"), 2, "loop (.each)"},
		{"loop on a value", configure("config.a = [1].map { |x| x }"), 2, "loop (.map)"},
		{"while", configure("while true\nend"), 2, "loop (while)"},
		{"unless", configure("unless x\nend"), 2, "conditional (unless)"},
		{"case", configure("case x\nend"), 2, "conditional (case)"},
		{"ternary", configure("config.a = true ? 1 : 2"), 2, "conditional (?:)"},
		{"def", "def f\nend\n", 1, "method definition"},
		{"require", "require 'yaml'\n", 1, "require"},
		{"method call", "puts \"x\"\n", 1, "method call or local variable \"puts\""},
		{"method value", configure("config.vm.box = name"), 2, "\"name\""},
		{"method on value", configure("config.a = \"x\".freeze"), 2, ".freeze"},
		{"setting as value", configure("config.a = config.b"), 2, "\"config\""},
		{"constant value", configure("config.a = RUBY_PLATFORM"), 2, "constant RUBY_PLATFORM"},
		{"local assignment", configure("name = \"x\""), 2, "local variable assignment"},
		{"operator", configure("config.a = 1 + 2"), 2, "operator \"+\""},
		{"operator assignment", configure("config.a += 1"), 2, "operator \"+=\""},
		{"or assignment", configure("config.a ||= 1"), 2, "operator \"||=\""},
		{"append", configure("config.a << 1"), 2, "operator \"<<\""},
		{"index", configure("config.a[\"x\"] = 1"), 2, "index access"},
		{"index on value", configure("config.a = [1][0]"), 2, "index access"},
		{"safe navigation", configure("config&.a = 1"), 2, "operator \"&.\""},
		{"percent literal", configure("config.a = %w[a b]"), 2, "percent literal"},
		{"regexp", configure("config.a = /x/"), 2, "regular expression"},
		{"character", configure("config.a = ?a"), 2, "character literal"},
		{"backticks", configure("config.a = `ls`"), 2, "backticks"},
		{"heredoc interpolation", configure("config.a = <<~E\n  #{x}\nE"), 2, "string interpolation"},
		{"heredoc method", configure("config.a = <<~E.strip\n  x\nE"), 2, ".strip"},
		{"instance variable", configure("config.a = @x"), 2, "instance variable"},
		{"lambda", configure("config.a = -> { 1 }"), 2, "Ruby code (->)"},
		{"splat", configure("config.vm.network *x"), 2, "splat"},
		{"block argument", configure("config.vm.provision(\"x\", &b)"), 2, "block arguments"},
		{"multiple assignment", configure("config.a = 1, 2"), 2, "multiple values"},
		{"adjacent strings", configure("config.a = \"x\" \"y\""), 2, "adjacent"},
		{"bare setting", configure("config.vm.box"), 2, "does nothing"},
		{"predicate", configure("config.vm.box?"), 2, "method call \"box?\""},
		{"block on other call", configure("config.vm.network \"x\" do |n| end"), 2, "block on \"vm.network\""},
		{"brace without parentheses", configure("config.vm.define \"a\" { |m| }"), 2, "needs parentheses"},
		{"outer variable", configure("config.vm.define \"a\" do |m|\n  config.vm.box = \"x\"\nend"), 3, "outer block"},
		{"outer variable in override", configure("config.vm.provider \"virtualbox\" do |v, o|\n  config.vm.box = \"x\"\nend"), 3, "only v or o"},
		{"too many parameters", configure("config.vm.define \"a\" do |a, b| end"), 2, "at most 1"},
		{"provider name", configure("config.vm.provider x do |v| end"), 2, "\"x\""},
		{"nested configure", configure("Vagrant.configure(\"2\") do |c| end"), 2, "inside another block"},
		{"version 1", "Vagrant.configure(\"1\") do |config|\nend\n", 1, "version 1"},
		{"version 3", "Vagrant.configure(\"3\") do |config|\nend\n", 1, "unknown configuration version"},
		{"v1 run", "Vagrant::Config.run do |config|\n  config.vm.box = \"x\"\nend\n", 1, "version 1"},
		{"has_plugin", configure("config.a = Vagrant.has_plugin?(\"x\")"), 2, "Vagrant.has_plugin?"},
		{"other Vagrant call", "Vagrant.has_plugin?(\"x\")\n", 1, "Vagrant.has_plugin?"},
		{"require_version empty", "Vagrant.require_version\n", 1, "one or more strings"},
		{"require_version type", "Vagrant.require_version 2\n", 1, "takes strings"},
		{"undefined global", configure("config.a = $x"), 2, "not defined"},
		{"global used before set", configure("config.a = $x") + "$x = 1\n", 2, "not defined"},
		{"global reassigned", "$x = 1\n" + configure("config.a = $x") + "$x = 2\n", 5, "reassigning"},
		{"missing end", "Vagrant.configure(\"2\") do |config|\n", 2, "missing its \"end\""},
		{"extra end", "end\n", 1, "unexpected \"end\""},
		{"skipped block without end", "Vagrant.configure(\"2\") do |config|\n config.vm.provider \"x\" do |v|\n", 2, "no matching end"},
		{"unterminated string", "\n$a = \"x\n", 2, "unterminated string"},
		{"unterminated heredoc", "$a = <<E\nx\n", 1, "unterminated heredoc"},
		{"heredoc at end", "$a = <<E", 1, "unterminated heredoc"},
		{"unterminated comment", "=begin\n", 1, "=end"},
		{"END section", "__END__\nx\n", 1, "__END__"},
		{"control character", "\x01", 1, "unexpected character"},
		{"invalid UTF-8", "\n\xff", 2, "UTF-8"},
		{"huge number", "$a = 99999999999999999999\n", 1, "too large"},
		{"number suffix", "$a = 1r\n", 1, "suffix"},
		{"endless range", "$a = (1..)\n", 1, "endless"},
		{"float range", "$a = 1.0..2\n", 1, "two integers"},
		{"deep value", "$a = " + strings.Repeat("[", 100), 1, "nested"},
		{"deep global", "$a0 = []\n" + globalChain(80, "$a%d = [$a%d]\n"), 66, "nested"},
		{"global expansion", "$a0 = [1,1,1,1,1,1,1,1]\n" + globalChain(30, "$a%d = [$a%[2]d, $a%[2]d]\n"), 16, "too large"},
		{"deep blocks", configure(strings.Repeat("config.vm.define \"a\" do |config|\n", 40)), 33, "nested more than"},
		{"too big", strings.Repeat("#", maxSize+1), 1, "at most"},
		{"template with more", packageTemplate + "puts 1\n", 1, "version 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := Parse("Vagrantfile", []byte(tt.src))
			var diags source.Diagnostics
			if !errors.As(err, &diags) || f != nil {
				t.Fatalf("file %v, error %v; want diagnostics only", f, err)
			}
			d := diags[0]
			if d.Severity != source.Error || d.Pos.File != "Vagrantfile" || d.Pos.Column < 1 {
				t.Errorf("incomplete diagnostic %+v", d)
			}
			if d.Pos.Line != tt.line || !strings.Contains(d.Message, tt.want) {
				t.Errorf("got line %d %q, want line %d containing %q", d.Pos.Line, d.Message, tt.line, tt.want)
			}
		})
	}
}

func TestLoops(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			"skipped providers",
			configure("[\"one\", \"two\"].each do |provider|\n  config.vm.provider provider do |v, override|\n    v.opts[\"memory\"] = \"2048\"\n  end\nend\nconfig.vm.box = \"after\""),
			"config\n  3 vm.provider \"one\"\n    skipped\n  3 vm.provider \"two\"\n    skipped\n  7 vm.box = \"after\"\n",
		},
		{
			"known provider and override",
			configure("['virtualbox', :hyperv].each do |p|\n  config.vm.provider p do |v, o|\n    v.name = p\n    o.a = [p, {k: p}, {p => 1}]\n  end\nend"),
			"config\n  3 vm.provider \"virtualbox\"\n    4 name = \"virtualbox\"\n   override\n    5 a = [\"virtualbox\" {k=\"virtualbox\"} {virtualbox=1}]\n  3 vm.provider :hyperv\n    4 name = :hyperv\n   override\n    5 a = [:hyperv {k=:hyperv} {hyperv=1}]\n",
		},
		{
			"nested, with machines",
			configure("[\"web\", \"db\"].each do |name|\n  config.vm.define name, primary: true do |m|\n    [:a, :b].each do |x|\n      m.vm.network name, id: x\n    end\n  end\nend"),
			"config\n  3 vm.define \"web\" | primary=true\n    5 vm.network \"web\" | id=:a\n    5 vm.network \"web\" | id=:b\n  3 vm.define \"db\" | primary=true\n    5 vm.network \"db\" | id=:a\n    5 vm.network \"db\" | id=:b\n",
		},
		{
			"layout and reuse of the name",
			configure("[\n  \"a\",\n]\n.each do |n| config.x = n end\n[\"b\"].each do |n|\n  config.y = n\nend"),
			"config\n  5 x = \"a\"\n  7 y = \"b\"\n",
		},
		{
			"top of the file",
			"[\">= 2\", \"< 3\"].each do |v|\n  Vagrant.require_version v\nend\n",
			"2 require [\">= 2\"]\n2 require [\"< 3\"]\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := Parse("Vagrantfile", []byte(tt.src))
			if err != nil {
				t.Fatalf("Parse: %v\n%s", err, tt.src)
			}
			if got := dumpFile(f); got != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

func TestLoopErrors(t *testing.T) {
	loop := func(list, body string) string {
		return configure(list + ".each do |n|\n" + body + "\nend")
	}
	items := func(n int) string { return "[" + strings.Repeat(`"a",`, n) + "]" }
	tests := []struct {
		name string
		src  string
		line int
		want string
	}{
		{"error in the body", loop(`["virtualbox"]`, "config.vm.provider n do |v|\n  v.a[1] = 2\nend"), 4, "index access"},
		{"one item fails", loop(`["x", "virtualbox"]`, "config.vm.provider n do |v|\n  v.a = 1 if true\nend"), 4, "modifier if"},
		{"interpolation", loop(`["a"]`, `config.vm.define "node-#{n}"`), 3, "string interpolation"},
		{"variable after the loop", configure("[\"a\"].each do |n| end\nconfig.x = n"), 3, "\"n\""},
		{"method on the variable", loop(`["a"]`, "n.upcase"), 3, "loop variable"},
		{"method on the value", loop(`["a"]`, "config.x = n.upcase"), 3, ".upcase"},
		{"assigning the variable", loop(`["a"]`, "n = 1"), 3, "local variable assignment"},
		{"assigning a global", "[\"a\"].each do |n|\n  $x = n\nend\n", 2, "inside a block"},
		{"configure in a loop", "[\"a\"].each do |n|\n  Vagrant.configure(\"2\") do |c| end\nend\n", 2, "inside another block"},
		{"block parameter of the same name", loop(`["a"]`, "config.vm.define n do |n| end"), 3, "loop variable"},
		{"variable of the same name", loop(`["a"]`, `["b"].each do |n| end`), 3, "already a variable"},
		{"parameter as variable", configure(`["a"].each do |config| end`), 2, "already a variable"},
		{"outer parameter as variable", configure("config.vm.define \"m\" do |m|\n  [\"a\"].each do |config| end\nend"), 3, "already a variable"},
		{"numbers", loop(`[1, 2]`, ""), 2, "strings and symbols"},
		{"nested list", loop(`[["a"]]`, ""), 2, "strings and symbols"},
		{"computed item", loop(`[name]`, ""), 2, "\"name\""},
		{"empty list", loop(`[]`, "anything"), 2, "empty list"},
		{"braces", configure(`["a"].each { |n| }`), 2, "only supported as"},
		{"no variable", configure("[\"a\"].each do\nend"), 2, "one variable"},
		{"two variables", configure(`["a"].each do |a, b| end`), 2, "one variable"},
		{"constant variable", configure(`["a"].each do |N| end`), 2, "name of the loop variable"},
		{"keyword variable", configure(`["a"].each do |if| end`), 2, "name of the loop variable"},
		{"other method", configure("[\"a\"].each_with_index do |n, i|\nend"), 2, "loop (.each_with_index)"},
		{"map", configure(`["a"].map { |n| n }`), 2, "loop (.map)"},
		{"after the end", configure(`["a"].each do |n| end.freeze`), 2, "operator \".\""},
		{"missing end", "[\"a\"].each do |n|\n", 2, "missing its \"end\""},
		{"too many items", loop(items(maxLoopItems+1), ""), 2, "more than 100 items"},
		{"too deep", configure(`["a"].each do |a| ["a"].each do |b| ["a"].each do |c| ["a"].each do |d| end end end end`), 2, "nested more than 3"},
		{"too much work", loop(items(maxLoopItems), strings.Repeat("config.a = 1\n", 1000)), 2, "read too much"},
		{
			"too much work when nested",
			configure(strings.Replace("L |a| L |b| L |c| end end end", "L", items(maxLoopItems)+".each do", 3)),
			2, "read too much",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := Parse("Vagrantfile", []byte(tt.src))
			var diags source.Diagnostics
			if !errors.As(err, &diags) || f != nil {
				t.Fatalf("file %v, error %v; want diagnostics only", f, err)
			}
			if d := diags[0]; d.Pos.Line != tt.line || !strings.Contains(d.Message, tt.want) {
				t.Errorf("got line %d %q, want line %d containing %q", d.Pos.Line, d.Message, tt.line, tt.want)
			}
		})
	}
}

// globalChain makes n globals, each built from the one before.
func globalChain(n int, format string) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, format, i, i-1)
	}
	return b.String()
}

func TestColumns(t *testing.T) {
	_, err := Parse("f", []byte("$é = \"ü\"; $b = nope\n"))
	want := "f:1:16: "
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("error %v, want prefix %q", err, want)
	}
}

func TestWarnings(t *testing.T) {
	src := "Vagrant.require_plugin \"p\"\n" + configure("config.vm.provider \"libvirt\" do |v| end\nconfig.a = {b: 1, c: 2, b: 3}")
	f, err := Parse("Vagrantfile", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, w := range f.Warnings {
		if w.Severity != source.Warning {
			t.Errorf("severity of %v", w)
		}
		lines = append(lines, w.Pos.Line)
	}
	if !reflect.DeepEqual(lines, []int{1, 4}) {
		t.Errorf("warnings on lines %v: %v", lines, f.Warnings)
	}
	if got := dumpFile(f); !strings.Contains(got, "a = {b=3 c=2}") {
		t.Errorf("repeated key: %s", got)
	}
}

// rubyTemplate is the box template as "vagrant package" renders it.
const rubyTemplate = `Vagrant::Config.run do |config|
  # This Vagrantfile is auto-generated by ` + "`vagrant package`" + ` to contain
  # the MAC address of the box. Custom configuration should be placed in
  # the actual ` + "`Vagrantfile`" + ` in this box.
  config.vm.base_mac = "080027ABCDEF"
end

# Load include vagrant file if it exists after the auto-generated
# so it can override any of the settings
include_vagrantfile = File.expand_path("../include/_Vagrantfile", __FILE__)
load include_vagrantfile if File.exist?(include_vagrantfile)
`

func TestBoxTemplate(t *testing.T) {
	for name, src := range map[string]string{
		"as written":       rubyTemplate,
		"CRLF":             strings.ReplaceAll(rubyTemplate, "\n", "\r\n"),
		"no final newline": strings.TrimRight(rubyTemplate, "\n"),
		"no comments":      packageTemplate,
	} {
		t.Run(name, func(t *testing.T) {
			f, err := Parse("Vagrantfile", []byte(src))
			if err != nil {
				t.Fatal(err)
			}
			if len(f.Configs) != 1 || len(f.Configs[0]) != 1 || !reflect.DeepEqual(f.Includes, []string{"include/_Vagrantfile"}) {
				t.Fatalf("got %+v", f)
			}
			s, ok := f.Configs[0][0].(source.Setting)
			if !ok || !reflect.DeepEqual(s.Path, []string{"vm", "base_mac"}) || s.Value.Kind != source.String {
				t.Fatalf("got %+v", f.Configs[0][0])
			}
		})
	}
}

func FuzzParse(f *testing.F) {
	f.Add(rubyTemplate)
	f.Add(configure("config.vm.define \"a\", primary: true do |m|\n  m.vm.box = \"x\"\nend"))
	f.Add(configure("config.vm.provider \"x\" do |v|\n  v.a[1] = %w[] if /x/ =~ ?a\n  def b = 1\nend"))
	f.Add("$a = <<~E\n  x\\\n  y\nE\n$b = [$a, {a: 1..2, \"b\": :\"c\"}]\n")
	f.Add("Vagrant.require_version '>= 1'\n")
	f.Add("a.b\n.c(<<A, <<-B) { |x| }\nA\nB\n")
	f.Add(configure("[\"a\", :virtualbox].each do |n|\n  config.vm.provider n do |v|\n    v.x = [n]\n  end\n  [n].each do |m| end\nend"))
	f.Fuzz(func(t *testing.T, src string) {
		file, err := Parse("Vagrantfile", []byte(src))
		var diags source.Diagnostics
		if (file == nil) == (err == nil) || err != nil && (!errors.As(err, &diags) || len(diags) == 0) {
			t.Fatalf("file %v, error %v", file, err)
		}
	})
}

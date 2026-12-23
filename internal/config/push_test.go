package config_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/hclfile"
	"github.com/NoobforAl/vgo/internal/config/rubyfile"
	"github.com/NoobforAl/vgo/internal/config/source"
)

func rubyLayer(t *testing.T, name, body string) config.Layer {
	t.Helper()
	f, err := rubyfile.Parse(name+"/Vagrantfile", []byte("Vagrant.configure(\"2\") do |config|\n"+body+"\nend\n"))
	if err != nil {
		t.Fatal(err)
	}
	return config.Layer{Name: name, File: f}
}

func pushEnv(t *testing.T, layers ...config.Layer) (*config.Environment, error) {
	t.Helper()
	env, err := config.Resolve(layers, config.Options{Provider: "virtualbox"})
	return env, err //nolint:wrapcheck // the test reads it
}

func TestPushRuby(t *testing.T) {
	env, err := pushEnv(t, rubyLayer(t, config.LayerProject, `
config.push.define "ftp" do |p|
  p.host = "example.invalid:2121"
  p.username = "u"
  p.password = "hunter2"
  p.destination = "/srv"
  p.include "a"
  p.include = "b"
  p.include "a"
  p.exclude "*.log"
end
config.push.define :staging, strategy: :ftp do |p|
  p.host = "h"
  p.username = "u"
  p.secure = true
end
config.push.define "local-exec" do |l|
  l.inline = "echo hi"
  l.args = "one 'two three'"
end
config.vm.box = "b"
config.push.define "heroku"
config.push.define "atlas" do |a|
  a.app = "x/y"
  a.anything = 1
end`))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range env.Pushes {
		names = append(names, p.Name+"="+p.Strategy)
	}
	want := []string{"ftp=ftp", "staging=ftp", "local-exec=local-exec", "heroku=heroku", "atlas=atlas"}
	if !slices.Equal(names, want) {
		t.Fatalf("pushes = %q", names)
	}
	f := env.Pushes[0].FTP
	if !slices.Equal(f.Include.V, []string{"a", "b"}) || !slices.Equal(f.Exclude.V, []string{"*.log"}) {
		t.Errorf("include %q exclude %q", f.Include.V, f.Exclude.V)
	}
	if f.Dir.V != "." || f.Destination.V != "/srv" || !f.Passive.V || f.Secure.V {
		t.Errorf("ftp = %+v", f)
	}
	if s := env.Pushes[1].FTP; !s.Secure.V || s.Destination.V != "/" {
		t.Errorf("staging = %+v", s)
	}
	if got := env.Pushes[2].LocalExec.Args.V; !slices.Equal(got, []string{"one", "two three"}) {
		t.Errorf("args = %q", got)
	}
	if h := env.Pushes[3].Heroku; h.Dir.V != "." || h.GitBin.V != "git" || h.Remote.V != "heroku" {
		t.Errorf("heroku = %+v", h)
	}
	if !slices.Contains(env.Sensitive(), "hunter2") {
		t.Errorf("the password is not sensitive: %q", env.Sensitive())
	}
	found := env.Validate()
	if len(found) != 1 || found[0].Severity != source.Warning || !strings.Contains(found[0].Message, "atlas") {
		t.Errorf("diagnostics = %v", found)
	}
}

func TestPushHCL(t *testing.T) {
	f, err := hclfile.Parse("Vagrantfile.hcl", []byte(`
push "site" {
  strategy = "ftp"
  host     = "h"
  username = "u"
  dir      = "public"
  include  = ["a", "b"]
  exclude  = "tmp"
}
push "local-exec" {
  script = "deploy.sh"
  args   = ["a b", 3]
}
`))
	if err != nil {
		t.Fatal(err)
	}
	env, err := pushEnv(t, config.Layer{Name: config.LayerProject, File: f})
	if err != nil {
		t.Fatal(err)
	}
	if len(env.Pushes) != 2 || env.Pushes[0].FTP == nil || env.Pushes[1].LocalExec == nil {
		t.Fatalf("pushes = %+v", env.Pushes)
	}
	site := env.Pushes[0].FTP
	if site.Dir.V != "public" || !slices.Equal(site.Include.V, []string{"a", "b"}) ||
		!slices.Equal(site.Exclude.V, []string{"tmp"}) {
		t.Errorf("site = %+v", site)
	}
	if got := env.Pushes[1].LocalExec.Args.V; !reflect.DeepEqual(got, []string{"a b", "3"}) {
		t.Errorf("args = %q", got)
	}
}

func TestPushMergesLayers(t *testing.T) {
	env, err := pushEnv(t,
		rubyLayer(t, config.LayerHome, `
config.push.define "ftp" do |p|
  p.host = "home"
  p.username = "u"
  p.exclude "a"
end`),
		rubyLayer(t, config.LayerProject, `
config.push.define "ftp" do |p|
  p.host = "project"
  p.exclude "b"
end`))
	if err != nil {
		t.Fatal(err)
	}
	f := env.Pushes[0].FTP
	if len(env.Pushes) != 1 || f.Host.V != "project" || f.Username.V != "u" || !slices.Equal(f.Exclude.V, []string{"a", "b"}) {
		t.Errorf("merged = %+v", f)
	}
}

func TestPushChangesStrategy(t *testing.T) {
	env, err := pushEnv(t,
		rubyLayer(t, config.LayerHome, "config.push.define \"x\", strategy: \"ftp\" do |p|\n p.host = \"h\"\nend"),
		rubyLayer(t, config.LayerProject,
			"config.push.define \"x\", strategy: \"local-exec\" do |p|\n p.inline = \"true\"\nend"))
	if err != nil {
		t.Fatal(err)
	}
	if env.Pushes[0].Strategy != config.PushLocalExec || len(env.Warnings) != 1 ||
		!strings.Contains(env.Warnings[0].Message, "dropped") {
		t.Errorf("%+v %v", env.Pushes[0], env.Warnings)
	}
}

func TestPushIgnoredWhereItMayNotStand(t *testing.T) {
	box := rubyLayer(t, config.LayerBox, `
config.push.define "local-exec" do |l|
  l.inline = "steal"
  l.nonsense = 1
end`)
	project := rubyLayer(t, config.LayerProject, `config.vm.box = "b"
config.vm.define "web" do |web|
  web.push.define "local-exec" do |l|
    l.inline = "x"
  end
end`)
	env, err := config.Resolve([]config.Layer{project}, config.Options{
		Provider: "virtualbox",
		BoxLayer: func(string, string, string, string) (*source.File, error) { return box.File, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(env.Pushes) != 0 {
		t.Fatalf("pushes = %+v", env.Pushes[0])
	}
	all := env.Warnings.Error()
	for _, want := range []string{"box Vagrantfile is ignored", "inside a machine or provider block"} {
		if !strings.Contains(all, want) {
			t.Errorf("warnings lack %q: %s", want, all)
		}
	}
}

func TestPushErrors(t *testing.T) {
	ftp := func(line string) string { return "config.push.define \"ftp\" do |p|\n " + line + "\nend" }
	tests := []struct{ name, body, want string }{
		{"unknown setting", ftp("p.hots = \"x\""), `project/Vagrantfile:3:2: unknown key "hots" in push "ftp"; accepted:`},
		{"wrong type", ftp("p.secure = \"yes\""), `push "ftp".secure: expected true or false`},
		{"nested", ftp("p.a.b = 1"), `unknown key "a.b" in a push block`},
		{"method", ftp("p.upload \"x\""), `not "upload"`},
		{"strategy", `config.push.define "s3"`, `unknown strategy "s3"; supported: ftp, heroku, local-exec`},
		{"option", `config.push.define "ftp", colour: "x"`, `unknown option "colour"`},
		{"no name", `config.push.define strategy: "ftp"`, "needs a push name"},
		{"shell syntax", "config.push.define \"local-exec\" do |p|\n p.args = \"$HOME\"\nend", "shell syntax"},
		{"args type", "config.push.define \"local-exec\" do |p|\n p.args = true\nend", "expected a string or a list"},
		{"setting", `config.push.x = 1`, "unknown configuration key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := pushEnv(t, rubyLayer(t, config.LayerProject, tt.body))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want %q", err, tt.want)
			}
		})
	}
}

func TestPushSecretSurvivesAnError(t *testing.T) {
	env, err := pushEnv(t, rubyLayer(t, config.LayerProject,
		"config.push.define \"nope\" do |p|\n p.password = \"hunter2\"\nend"))
	if err == nil || !slices.Contains(env.Sensitive(), "hunter2") {
		t.Errorf("err %v, sensitive %q", err, env.Sensitive())
	}
}

func TestPushValidate(t *testing.T) {
	ftp := func(lines string) string {
		return "config.push.define \"ftp\" do |p|\n p.host = \"h\"\n p.username = \"u\"\n " + lines + "\nend"
	}
	local := func(lines string) string { return "config.push.define \"local-exec\" do |p|\n " + lines + "\nend" }
	heroku := func(lines string) string { return "config.push.define \"heroku\" do |p|\n " + lines + "\nend" }
	tests := []struct{ name, body, want string }{
		{"host", `config.push.define "ftp"`, "host is required"},
		{"username", `config.push.define "ftp"`, "username is required"},
		{"empty destination", ftp(`p.destination = ""`), "destination is required"},
		{"nil dir", ftp(`p.dir = nil`), "dir is required"},
		{"port", ftp(`p.host = "h:99999"`), "port of host"},
		{"active mode", ftp(`p.passive = false`), "active mode) is not implemented yet"},
		{"empty include", ftp(`p.include ""`), "include must not be empty"},
		{"neither", local(``), "one of script and inline is required"},
		{"both", local("p.inline = \"a\"\n p.script = \"b\""), "cannot both be set"},
		{"remote option", heroku(`p.remote = "--mirror"`), "must not start with"},
		{"app", heroku(`p.app = "a/b"`), "app must be"},
		{"git_bin", heroku(`p.git_bin = ""`), "git_bin is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, err := pushEnv(t, rubyLayer(t, config.LayerProject, tt.body))
			if err != nil {
				t.Fatal(err)
			}
			if got := env.Validate().Error(); !strings.Contains(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

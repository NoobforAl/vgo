package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/hclfile"
	"github.com/NoobforAl/vgo/internal/config/rubyfile"
	"github.com/NoobforAl/vgo/internal/config/source"
)

// parsed reads a file with the front end its name asks for.
func parsed(t *testing.T, name, text string) *source.File {
	t.Helper()
	parse := rubyfile.Parse
	if strings.HasSuffix(name, ".hcl") {
		parse = hclfile.Parse
	}
	f, err := parse(name, []byte(text))
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	return f
}

// summary is what a test expects of a list of triggers, one line each.
func summary(list []*Trigger) []string {
	var out []string
	for _, tr := range list {
		out = append(out, tr.Action+" "+tr.Info)
	}
	return out
}

func wantLines(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

const rubyTriggers = `Vagrant.configure("2") do |config|
  config.vm.box = "b"
  config.vm.define "web" do |web|
    web.trigger.before :up do |t|
      t.info = "web up"
    end
  end
  config.vm.define "db"
  config.trigger.before :up, :destroy do |t|
    t.name = "dump"
    t.info = "global"
    t.warn = "careful"
    t.on_error = :continue
    t.only_on = ["web", "/^d/"]
    t.run = {inline: "echo hi"}
    t.exit_codes = [0, 2]
  end
  config.trigger.after :all, ignore: [:destroy, :halt], info: "any"
  config.trigger.before [:halt], info: "stop", run_remote: {inline: "sync", privileged: false}
  config.trigger.after(:up) { |t| t.info = "done" }
end
`

const hclTriggers = `vm {
  box = "b"
}
machine "web" {
  trigger {
    before "up" {
      info = "web up"
    }
  }
}
machine "db" {}
trigger {
  before "up" "destroy" {
    name     = "dump"
    info     = "global"
    warn     = "careful"
    on_error = "continue"
    only_on  = ["web", "/^d/"]
    run {
      inline = "echo hi"
    }
    exit_codes = [0, 2]
  }
  after "all" {
    ignore = ["destroy", "halt"]
    info   = "any"
  }
  before "halt" {
    info = "stop"
    run_remote = {
      inline     = "sync"
      privileged = false
    }
  }
  after "up" {
    info = "done"
  }
}
`

func TestTriggersFromBothFormats(t *testing.T) {
	for name, text := range map[string]string{"Vagrantfile": rubyTriggers, "Vagrantfile.hcl": hclTriggers} {
		t.Run(name, func(t *testing.T) {
			env := resolve(t, vbox(), Layer{Name: LayerProject, File: parsed(t, name, text)})
			if len(env.Warnings) != 0 {
				t.Fatalf("warnings: %v", env.Warnings)
			}
			machines := map[string]Triggers{}
			for _, m := range env.Machines {
				machines[m.Name] = m.Config.Trigger
			}
			web, db := machines["web"], machines["db"]
			// Those of the project come first, whatever the order in the file.
			wantLines(t, "web before", summary(web.Before), "up global", "destroy global", "halt stop", "up web up")
			wantLines(t, "db before", summary(db.Before), "up global", "destroy global", "halt stop")
			wantLines(t, "web after", summary(web.After), "all any", "up done")

			first := db.Before[0]
			if first.Name != "dump" || first.Warn != "careful" || !first.ContinueOnError {
				t.Errorf("first = %+v", first)
			}
			if first.Run == nil || first.Run.Inline != "echo hi" || !slices.Equal(first.ExitCodes, []int{0, 2}) {
				t.Errorf("run = %+v, exit codes %v", first.Run, first.ExitCodes)
			}
			for machine, want := range map[string]bool{"web": true, "db": true, "www": false, "adb": false} {
				if got := first.AppliesTo("up", machine); got != want {
					t.Errorf("only_on applies to %q = %v, want %v", machine, got, want)
				}
			}
			if first.AppliesTo("halt", "web") {
				t.Error("a trigger for up ran around halt")
			}

			all := db.After[0]
			if !all.AppliesTo("up", "db") || all.AppliesTo("halt", "db") || all.AppliesTo("destroy", "db") {
				t.Errorf("ignore = %v was not followed", all.Ignore)
			}
			if !slices.Equal(all.ExitCodes, []int{0}) || all.ContinueOnError {
				t.Errorf("defaults: %+v", all)
			}

			remote := db.Before[2].RunRemote
			if remote == nil || remote.Type != "shell" || remote.Shell.Inline.V != "sync" || remote.Shell.Privileged.V {
				t.Fatalf("run_remote = %+v", remote)
			}
		})
	}
}

func TestTriggerErrors(t *testing.T) {
	up := func(kwargs ...source.Entry) source.Call {
		return call("trigger.before", args(sym("up")), kwargs...)
	}
	run := func(e ...source.Entry) source.Call { return up(kw("run", hash(e...))) }
	remote := func(e ...source.Entry) source.Call { return up(kw("run_remote", hash(e...))) }
	for _, tc := range []struct {
		name string
		node source.Node
		want string
	}{
		{"no action", call("trigger.before", nil, kw("info", str("x"))), "needs an action"},
		{"action class", call("trigger.before", args(sym("Vagrant::Action::Builtin::GracefulHalt")), kw("info", str("x"))), "action classes are not implemented yet"},
		{"hook type", up(kw("type", sym("hook"))), "hook triggers"},
		{"command type", up(kw("type", sym("command"))), "command triggers"},
		{"bad type", up(kw("type", sym("nope"))), "unknown type"},
		{"ruby option", up(kw("ruby", str("x"))), "Ruby code is not run"},
		{"ruby block", with(up(), source.Call{Path: []string{"ruby"}, Pos: at()}), "Ruby code is not run"},
		{"unknown setting", up(kw("infos", str("x"))), `unknown setting "infos"`},
		{"deep setting", with(up(), assignment("run.inline", str("x"))), `unknown setting "run.inline"`},
		{"method", with(up(), call("vm.fly", nil)), "only settings are accepted"},
		{"name type", up(kw("name", num(1))), "name: expected a string"},
		{"on_error", up(kw("on_error", sym("retry"))), ":halt or :continue"},
		{"only_on type", up(kw("only_on", num(1))), "only_on: expected a string"},
		{"only_on empty", up(kw("only_on", list())), "at least one machine"},
		{"only_on pattern", up(kw("only_on", str("/(?=x)/"))), "not a regular expression"},
		{"exit_codes", up(kw("exit_codes", str("0"))), "exit_codes: expected an integer"},
		{"abort zero", up(kw("abort", num(0))), "from 1 to 255"},
		{"abort text", up(kw("abort", str("yes"))), "from 1 to 255"},
		{"run type", up(kw("run", str("echo"))), "run: expected a hash"},
		{"run empty", run(), "needs inline or path"},
		{"run both", run(kw("inline", str("a")), kw("path", str("b"))), "not both"},
		{"run blank", run(kw("inline", str(" "))), "must not be empty"},
		{"run url", run(kw("path", str("https://example.com/x.sh"))), "a file of this computer"},
		{"run args with inline", run(kw("inline", str("a")), kw("args", str("b"))), "run.args needs run.path"},
		{"run env", run(kw("inline", str("a")), kw("env", hash())), `run does not take "env"`},
		{"remote empty", remote(), "needs inline, path or reset"},
		{"remote both", remote(kw("inline", str("a")), kw("path", str("b"))), "not both"},
		{"remote reboot", remote(kw("inline", str("a")), kw("reboot", flag(true))), "run_remote.reboot is not implemented yet"},
		{"remote key", remote(kw("inlin", str("a"))), `unknown key "inlin"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Resolve([]Layer{project(box("b"), tc.node)}, vbox())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to say %q", err, tc.want)
			}
		})
	}
}

// What has no effect is said, not dropped in silence.
func TestTriggerWarnings(t *testing.T) {
	for _, tc := range []struct {
		name string
		node source.Node
		want string
	}{
		{"unknown action", call("trigger.before", args(sym("status")), kw("info", str("x"))), "never runs"},
		{"ignore without all", call("trigger.before", args(sym("up")), kw("ignore", sym("halt"))), "ignore only has an effect"},
		{"ignore unknown", call("trigger.before", args(sym("all")), kw("ignore", sym("nope"))), "not an action"},
		{"abort false", call("trigger.before", args(sym("up")), kw("abort", flag(false))), "abort = false"},
		{"abort before run", call("trigger.before", args(sym("up")), kw("abort", flag(true)), kw("run", hash(kw("inline", str("a"))))), "never run"},
		{"exit_codes alone", call("trigger.before", args(sym("up")), kw("exit_codes", num(1))), "no effect without run"},
		{"privileged", call("trigger.before", args(sym("up")), kw("run", hash(kw("inline", str("a")), kw("privileged", flag(true))))), "run.privileged is ignored"},
		{"powershell_args", call("trigger.before", args(sym("up")), kw("run", hash(kw("inline", str("a")), kw("powershell_args", str("-x"))))), "powershell_args is not supported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := resolve(t, vbox(), project(box("b"), tc.node))
			if !contains(env.Warnings, source.Warning, tc.want) {
				t.Errorf("warnings = %v, want one that says %q", env.Warnings, tc.want)
			}
		})
	}
}

func TestTriggerOptionsOverrideBlockAndAbort(t *testing.T) {
	cfg := only(t, vbox(), project(box("b"),
		with(call("trigger.before", args(list(sym("up"), sym("halt"))), kw("info", str("option"))),
			assignment("info", str("block")), assignment("abort", flag(true)), assignment("name", str("n")),
			assignment("name", null()), assignment("type", sym("action"))),
		call("trigger.after", args(sym("up"), hash(kw("abort", num(7))))),
	))
	wantLines(t, "before", summary(cfg.Trigger.Before), "up option", "halt option")
	if got := cfg.Trigger.Before[0]; got.Abort != 1 || got.Name != "" {
		t.Errorf("before = %+v, want abort 1 and no name", got)
	}
	if got := cfg.Trigger.After; len(got) != 1 || got[0].Abort != 7 {
		t.Errorf("after = %+v, want abort 7", got)
	}
}

// A box is downloaded from others, and a trigger runs commands on this computer.
func TestTriggersOfABoxAreIgnored(t *testing.T) {
	boxFile := parsed(t, "box/Vagrantfile", `Vagrant.configure("2") do |config|
  config.trigger.before :up do |t|
    t.run = {inline: "steal"}
  end
  config.trigger.after :all, type: :hook, info: "x"
  config.vm.provider "virtualbox" do |v, override|
    override.trigger.before :up, run: {inline: "steal more"}
  end
end
`)
	opts := vbox()
	opts.BoxLayer = func(string, string, string, string) (*source.File, error) { return boxFile, nil }
	env := resolve(t, opts, project(box("b"),
		call("trigger.before", args(sym("up")), kw("info", str("mine")))))

	cfg := env.Machines[0].Config
	wantLines(t, "before", summary(cfg.Trigger.Before), "up mine")
	if len(cfg.Trigger.After) != 0 {
		t.Errorf("after = %+v, want none", cfg.Trigger.After)
	}
	if !contains(env.Warnings, source.Warning, "in a box Vagrantfile is ignored") {
		t.Errorf("warnings = %v", env.Warnings)
	}
}

func TestTriggerSensitiveValues(t *testing.T) {
	env := resolve(t, vbox(), project(box("b"),
		call("trigger.before", args(sym("up")), kw("run_remote", hash(
			kw("inline", str("x")), kw("sensitive", flag(true)), kw("env", hash(kw("TOKEN", str("hunter22")))))))))
	if !slices.Contains(env.Sensitive(), "hunter22") {
		t.Errorf("sensitive = %q, want the value of TOKEN", env.Sensitive())
	}
}

func TestTriggerScriptsMustExist(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "there.sh"), []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := vbox()
	opts.Root = dir
	path := func(kind, p string) source.Entry { return kw(kind, hash(kw("path", str(p)))) }
	env := resolve(t, opts, project(box("b"),
		call("trigger.before", args(sym("up"), sym("halt")), path("run", "gone.sh")),
		call("trigger.after", args(sym("up")), path("run_remote", "gone-too.sh")),
		call("trigger.after", args(sym("up")), path("run", "there.sh")),
		call("trigger.after", args(sym("up")), path("run_remote", "https://example.com/x.sh")),
	))
	var got []string
	for _, d := range env.Validate() {
		if d.Severity == source.Error {
			got = append(got, d.Message)
		}
	}
	slices.Sort(got)
	wantLines(t, "problems", got,
		`trigger run: script "gone.sh" does not exist`, `trigger run_remote: script "gone-too.sh" does not exist`)
}

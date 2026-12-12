package config

import (
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// The helpers below build source values the way the readers would.

var line int

func at() source.Pos {
	line++
	return source.Pos{File: "Vagrantfile", Line: line, Column: 1}
}

func str(s string) source.Value { return source.Value{Kind: source.String, Str: s} }
func sym(s string) source.Value { return source.Value{Kind: source.Symbol, Str: s} }
func num(n int64) source.Value  { return source.Value{Kind: source.Int, Int: n} }
func flag(b bool) source.Value  { return source.Value{Kind: source.Bool, Bool: b} }
func null() source.Value        { return source.Value{Kind: source.Null} }
func span(a, b int64) source.Value {
	return source.Value{Kind: source.Range, Lo: a, Hi: b}
}

func list(v ...source.Value) source.Value { return source.Value{Kind: source.List, List: v} }

func hash(e ...source.Entry) source.Value { return source.Value{Kind: source.Map, Map: e} }

func kw(k string, v source.Value) source.Entry { return source.Entry{Key: k, Value: v, Pos: at()} }

// assignment is "config.<path> = v".
func assignment(path string, v source.Value) source.Setting {
	return source.Setting{Path: strings.Split(path, "."), Value: v, Pos: at()}
}

func call(path string, args []source.Value, kwargs ...source.Entry) source.Call {
	return source.Call{Path: strings.Split(path, "."), Args: args, Kwargs: kwargs, Pos: at()}
}

func args(v ...source.Value) []source.Value { return v }

func with(c source.Call, body ...source.Node) source.Call {
	c.Block = &source.Block{Body: body, Pos: c.Pos}
	return c
}

func override(c source.Call, nodes ...source.Node) source.Call {
	if c.Block == nil {
		c.Block = &source.Block{Pos: c.Pos}
	}
	c.Block.Override, c.Block.HasOverride = nodes, true
	return c
}

func network(kind string, kwargs ...source.Entry) source.Call {
	return call("vm.network", args(str(kind)), kwargs...)
}

func folder(host, guest string, kwargs ...source.Entry) source.Call {
	return call("vm.synced_folder", args(str(host), str(guest)), kwargs...)
}

func shell(name, inline string, kwargs ...source.Entry) source.Call {
	opts := []source.Entry{kw("type", str("shell"))}
	if inline != "" {
		opts = append(opts, kw("inline", str(inline)))
	}
	return call("vm.provision", args(str(name)), append(opts, kwargs...)...)
}

func virtualbox(body ...source.Node) source.Call {
	return with(call("vm.provider", args(str("virtualbox"))), body...)
}

func define(name string, body []source.Node, kwargs ...source.Entry) source.Call {
	return with(call("vm.define", args(str(name)), kwargs...), body...)
}

func box(name string) source.Setting { return assignment("vm.box", str(name)) }

func fileOf(nodes ...source.Node) *source.File {
	return &source.File{Path: "Vagrantfile", Configs: [][]source.Node{nodes}}
}

func project(nodes ...source.Node) Layer { return Layer{Name: LayerProject, File: fileOf(nodes...)} }

func home(nodes ...source.Node) Layer {
	f := fileOf(nodes...)
	f.Path = "home/Vagrantfile"
	return Layer{Name: LayerHome, File: f}
}

func vbox() Options { return Options{Provider: "virtualbox"} }

// resolve resolves layers that are expected to decode cleanly.
func resolve(t *testing.T, opts Options, layers ...Layer) *Environment {
	t.Helper()
	env, err := Resolve(layers, opts)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	return env
}

// only resolves a project with one machine and returns its configuration.
func only(t *testing.T, opts Options, layers ...Layer) *Config {
	t.Helper()
	env := resolve(t, opts, layers...)
	if len(env.Machines) != 1 {
		t.Fatalf("got %d machines, want 1", len(env.Machines))
	}
	return env.Machines[0].Config
}

func contains(diags source.Diagnostics, severity source.Severity, text string) bool {
	for _, d := range diags {
		if d.Severity == severity && strings.Contains(d.String(), text) {
			return true
		}
	}
	return false
}

package core_test

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/test/fakes"
)

func names(machines []*core.Machine) string {
	out := make([]string, 0, len(machines))
	for _, m := range machines {
		out = append(out, m.Name())
	}
	return strings.Join(out, " ")
}

func TestTargets(t *testing.T) {
	f := newFixture(t, multi)
	e := f.open()
	tests := []struct {
		name  string
		names []string
		opts  core.TargetOptions
		want  string
		err   error
		class string
	}{
		{name: "all", want: "web1 db web2"},
		{name: "teardown", opts: core.TargetOptions{Reverse: true}, want: "web2 db web1"},
		{name: "autostart", opts: core.TargetOptions{Autostart: true}, want: "web1 db"},
		{name: "a name overrides autostart", names: []string{"web2"}, opts: core.TargetOptions{Autostart: true}, want: "web2"},
		{name: "given order", names: []string{"web2", "web1"}, want: "web2 web1"},
		{name: "expression", names: []string{"/^web/"}, want: "web1 web2"},
		{name: "once", names: []string{"web2", "/web/", "web2"}, want: "web2 web1"},
		{name: "primary", opts: core.TargetOptions{Single: true}, want: "db"},
		{name: "the one named", names: []string{"web1"}, opts: core.TargetOptions{Single: true}, want: "web1"},
		{name: "several for one", names: []string{"/web/"}, opts: core.TargetOptions{Single: true}, want: "db"},
		{
			name: "unknown", names: []string{"web1", "nope"},
			err: core.ErrMachineNotFound, class: "Vagrant::Errors::MachineNotFound",
		},
		{name: "no match", names: []string{"/x/"}, err: core.ErrNoMatch, class: "Vagrant::Errors::VMNoMatchError"},
		{name: "bad expression", names: []string{"/(/"}, err: core.ErrBadPattern, class: "Vagrant::Errors::VMNoMatchError"},
	}
	for _, tt := range tests {
		got, err := e.Targets(t.Context(), tt.names, tt.opts)
		if !errors.Is(err, tt.err) || (tt.err != nil && apperr.Class(err) != tt.class) {
			t.Errorf("%s: error %v", tt.name, err)
		}
		if names(got) != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, names(got), tt.want)
		}
	}
	if m, _ := e.Targets(t.Context(), []string{"db"}, core.TargetOptions{}); len(m) != 1 || m[0] != f.machine(e, "db") {
		t.Error("a machine is made twice")
	}
}

func TestNoPrimaryAndNoAutostart(t *testing.T) {
	f := newFixture(t, `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.define "a", autostart: false
  c.vm.define "b", autostart: false
end
`)
	e := f.open()
	_, err := e.Targets(t.Context(), nil, core.TargetOptions{Single: true})
	if !errors.Is(err, core.ErrMultiVMTargetRequired) || apperr.Class(err) != "Vagrant::Errors::MultiVMTargetRequired" {
		t.Errorf("got %v", err)
	}
	got, err := e.Targets(t.Context(), nil, core.TargetOptions{Autostart: true})
	if err != nil || len(got) != 0 {
		t.Errorf("got %q, %v", names(got), err)
	}
}

func TestDefaultProvider(t *testing.T) {
	type p struct {
		name     string
		priority int
		unusable bool
		explicit bool // not defaultable
		costly   bool // must not be asked whether it is usable
	}
	standard := []p{{name: "low", priority: 1}, {name: "beta", priority: 7}, {name: "alpha", priority: 7}}
	tests := []struct {
		name       string
		providers  []p
		configured []string
		env        map[string]string
		want       string
		err        error
	}{
		{name: "priority, then name", providers: standard, want: "alpha"},
		{name: "variable", providers: standard, env: map[string]string{"VAGRANT_DEFAULT_PROVIDER": "low"}, want: "low"},
		{name: "configured", providers: standard, configured: []string{"low", "beta"}, want: "low"},
		{
			name: "configured and preferred", providers: standard, configured: []string{"low", "beta"},
			env: map[string]string{"VAGRANT_PREFERRED_PROVIDERS": " alpha , beta"}, want: "beta",
		},
		{
			name: "configured before preferred", providers: standard, configured: []string{"low"},
			env: map[string]string{"VAGRANT_PREFERRED_PROVIDERS": "beta"}, want: "low",
		},
		{name: "preferred", providers: standard, env: map[string]string{"VAGRANT_PREFERRED_PROVIDERS": "gone,low,beta"}, want: "low"},
		{
			name:       "unusable are skipped",
			providers:  []p{{name: "a", priority: 9, unusable: true}, {name: "b"}},
			configured: []string{"a"}, want: "b",
		},
		{name: "not defaultable", providers: []p{{name: "docker", priority: 9, explicit: true}, {name: "b"}}, want: "b"},
		{
			name:      "not defaultable but configured",
			providers: []p{{name: "docker", explicit: true}, {name: "b", priority: 9}}, configured: []string{"docker"}, want: "docker",
		},
		{
			name:      "of a plugin, and not configured",
			providers: []p{{name: "plugged", explicit: true, costly: true}, {name: "b"}}, want: "b",
		},
		{
			name:       "of a plugin, and configured",
			providers:  []p{{name: "plugged", explicit: true, costly: true}, {name: "b", priority: 9}},
			configured: []string{"plugged"}, want: "plugged",
		},
		{name: "none usable", providers: []p{{name: "a", unusable: true}}, err: core.ErrNoDefaultProvider},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vagrantfile := "Vagrant.configure(\"2\") do |c|\n  c.vm.box = \"b\"\n"
			// A block of a provider vgo has never heard of counts too.
			for _, name := range tt.configured {
				vagrantfile += "  c.vm.provider \"" + name + "\"\n"
			}
			world := &fakes.World{}
			var descriptors []core.ProviderDescriptor
			for _, spec := range tt.providers {
				d := world.Descriptor(spec.name)
				d.Priority, d.Defaultable = spec.priority, !spec.explicit
				if spec.unusable {
					d.Usable = func(context.Context) error { return errBoom }
				}
				if d.Costly = spec.costly; d.Costly {
					d.Usable = func(context.Context) error {
						t.Error("the provider of a plugin was asked")
						return nil
					}
				}
				descriptors = append(descriptors, d)
			}
			f := newFixture(t, vagrantfile+"end\n", descriptors...)
			maps.Copy(f.env, tt.env)
			got, err := f.open().DefaultProvider(t.Context(), "default")
			if got != tt.want || !errors.Is(err, tt.err) {
				t.Errorf("got %q, %v", got, err)
			}
		})
	}
}

func TestProviderErrors(t *testing.T) {
	world := &fakes.World{}
	broken := world.Descriptor("broken")
	asked := 0
	broken.Usable = func(context.Context) error { asked++; return errors.New("no hypervisor") }
	f := newFixture(t, single, broken, world.Descriptor("fake"))
	e := f.open()

	tests := []struct {
		provider string
		err      error
		text     string
	}{
		{"nope", core.ErrProviderNotFound, "broken, fake"},
		{"FAKE", core.ErrProviderNotFoundSuggestion, "Did you mean 'fake'?"},
		{"broken", core.ErrProviderNotUsable, "no hypervisor"},
		{"broken", core.ErrProviderNotUsable, "'default'"},
	}
	for _, tt := range tests {
		_, err := e.Machine(t.Context(), "default", tt.provider)
		if !errors.Is(err, tt.err) || !strings.Contains(err.Error(), tt.text) {
			t.Errorf("%s: %v", tt.provider, err)
		}
	}
	if asked != 1 {
		t.Errorf("usability asked %d times", asked)
	}
	if _, err := e.Machine(t.Context(), "nope", ""); !errors.Is(err, core.ErrMachineNotFound) {
		t.Errorf("got %v", err)
	}
}

func TestAMachineKeepsItsProvider(t *testing.T) {
	world := &fakes.World{}
	high, low := world.Descriptor("high"), world.Descriptor("low")
	high.Priority = 9
	f := newFixture(t, single, high, low)

	stale, err := f.open().Machine(t.Context(), "default", "high")
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.open().Machine(t.Context(), "default", "low")
	if err != nil {
		t.Fatal(err)
	}
	f.do(m, "up")

	e := f.open()
	if got := f.machine(e, "default").ProviderName(); got != "low" {
		t.Errorf("provider %q", got)
	}
	_, err = e.Targets(t.Context(), nil, core.TargetOptions{Provider: "high"})
	if !errors.Is(err, core.ErrActiveDifferentProvider) ||
		apperr.Class(err) != "Vagrant::Errors::ActiveMachineWithDifferentProvider" ||
		!strings.Contains(err.Error(), "Active provider: low") || !strings.Contains(err.Error(), "Requested provider: high") {
		t.Errorf("got %v", err)
	}
	// A machine made before the other one existed finds out under the lock.
	if err := stale.Action(t.Context(), "up"); !errors.Is(err, core.ErrActiveDifferentProvider) {
		t.Errorf("got %v", err)
	}
	if n := len(world.Machines()); n != 1 {
		t.Errorf("%d machines", n)
	}

	f.do(m, "destroy")
	if got := f.machine(f.open(), "default").ProviderName(); got != "high" {
		t.Errorf("provider %q", got)
	}
}

func TestProviderOverridesPerMachine(t *testing.T) {
	world := &fakes.World{}
	f := newFixture(t, `Vagrant.configure("2") do |c|
  c.vm.box = "plain"
  c.vm.define "a"
  c.vm.define "b"
  c.vm.provider "docker" do |d, override|
    override.vm.box = "for-docker"
    override.vagrant.sensitive = ["hunter2"]
  end
end
`, world.Descriptor("docker"), world.Descriptor("other"))
	e := f.open()
	a, err := e.Machine(t.Context(), "a", "docker")
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Machine(t.Context(), "b", "other")
	if err != nil {
		t.Fatal(err)
	}
	if a.Config().VM.Box.V != "for-docker" || b.Config().VM.Box.V != "plain" {
		t.Errorf("boxes %q and %q", a.Config().VM.Box.V, b.Config().VM.Box.V)
	}
	if got := f.scrubber.Scrub("password hunter2"); strings.Contains(got, "hunter2") {
		t.Errorf("not scrubbed: %q", got)
	}
}

func TestInvalidMachineName(t *testing.T) {
	f := newFixture(t, `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.define "../escape"
end
`)
	if _, err := f.open().Machine(t.Context(), "../escape", ""); !errors.Is(err, state.ErrInvalidName) {
		t.Errorf("got %v", err)
	}
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

// Package config gives parsed configuration files their meaning. It decodes
// them into a typed model, merges the layers as Vagrant does, applies defaults
// and validates the result. It never runs anything a file says.
package config

import (
	"errors"
	"fmt"
	"slices"

	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/version"
)

// The layer names.
const (
	LayerBox     = "box"
	LayerHome    = "home"
	LayerProject = "project"
)

// maxBoxChanges bounds how often box and override layers may rename the box.
const maxBoxChanges = 5

// Layer is one configuration file and its place in the precedence order.
type Layer struct {
	Name string // LayerBox, LayerHome or LayerProject
	File *source.File
}

// Options is what Resolve needs besides the files.
type Options struct {
	Provider       string // the active provider, empty if not chosen
	LookupEnv      func(string) (string, bool)
	Root           string // project root; relative paths are checked from here
	VagrantVersion string // the version require_version is compared with
	// BoxLayer returns the Vagrantfile inside a box, or nil if the box is not
	// there or has none. The caller follows File.Includes, for this and for
	// every Layer. A nil BoxLayer means no box layer.
	BoxLayer func(box, version, architecture, provider string) (*source.File, error)
	// PluginTypes are what the installed plugins add to the accepted types.
	PluginTypes PluginTypes
}

// Environment is a resolved project.
type Environment struct {
	Machines []*Machine // in definition order
	// Pushes are the push definitions of the home and project files, in the
	// order their names first appear.
	Pushes []*Push
	// Vagrant holds the "vagrant" settings of the home and project files.
	Vagrant  VagrantSettings
	Warnings source.Diagnostics
	// IgnoreProvider makes Validate skip the checks of the provider's own
	// settings, for "validate --ignore-provider".
	IgnoreProvider bool

	root      string
	provider  string
	lookupEnv func(string) (string, bool)
	sensitive []string
	plugins   PluginTypes
}

// Machine is one machine of the environment.
type Machine struct {
	Name      string
	Primary   bool
	Autostart bool
	Config    *Config

	pos source.Pos
}

// Config is the merged and finalized configuration of one machine.
type Config struct {
	VM      VM
	SSH     SSH
	WinRM   WinRM
	RDP     RDP
	NFS     NFS
	SMB     SMB
	Vagrant VagrantSettings
	Trigger Triggers
}

// Sensitive returns every value that must be scrubbed from output. It includes
// values a later layer replaced.
func (e *Environment) Sensitive() []string {
	return slices.Clone(e.sensitive)
}

// Resolve merges the layers, lowest precedence first, into one configuration per
// machine. All problems found are returned together as source.Diagnostics. The
// environment is returned even then, so that its sensitive values can be
// scrubbed from the messages; it is not usable for anything else.
func Resolve(layers []Layer, opts Options) (*Environment, error) {
	d := &decoder{plugins: opts.PluginTypes}
	env := &Environment{root: opts.Root, provider: opts.Provider, lookupEnv: opts.LookupEnv, plugins: opts.PluginTypes}
	if env.lookupEnv == nil {
		env.lookupEnv = func(string) (string, bool) { return "", false }
	}

	var homePath, projectPath string
	for _, l := range layers {
		if l.Name == LayerProject && l.File != nil {
			projectPath = l.File.Path
		}
	}

	var all, shared []*fragment
	for _, l := range layers {
		if l.Name != LayerBox && l.Name != LayerHome && l.Name != LayerProject {
			d.errorf(source.Pos{}, "unknown layer %q; accepted: box, home, project", l.Name)
			continue
		}
		if l.File == nil {
			continue
		}
		if l.Name == LayerHome {
			homePath = l.File.Path
			if homePath != "" && homePath == projectPath {
				continue // the same file counts once
			}
		}
		frags := d.file(l.File, l.Name, opts.VagrantVersion)
		all = append(all, frags...)
		if l.Name != LayerBox {
			shared = append(shared, frags...)
		}
	}

	top := merged(shared)
	env.Vagrant = top.cfg.Vagrant
	env.Vagrant.finalize()

	names := top.machines
	if len(names) == 0 {
		names = []string{"default"}
	}

	boxes := map[boxKey][]*fragment{}
	for _, name := range names {
		sub := top.subs[name]
		if sub == nil {
			sub = &subMachine{pos: source.Pos{File: projectPath}}
		}
		base := append(slices.Clone(all), sub.blocks...)
		frag := d.layered(base, opts, boxes)
		m := &Machine{
			Name:      name,
			Autostart: sub.autostart.State == Unset || sub.autostart.V, // nil is false
			Config:    frag.finalize(env),
			pos:       sub.pos,
		}
		env.Machines = append(env.Machines, m)
	}
	d.markPrimary(env.Machines, top)
	env.Pushes = d.pushes(top.pushes)

	env.sensitive = append(env.sensitive, d.sensitive...)
	env.sensitive = unique(env.sensitive)

	var problems, warnings source.Diagnostics
	for _, diag := range unique(d.diags) {
		if diag.Severity == source.Warning {
			warnings = append(warnings, diag)
		} else {
			problems = append(problems, diag)
		}
	}
	env.Warnings = warnings
	if len(problems) > 0 {
		return env, problems
	}
	return env, nil
}

func (d *decoder) markPrimary(machines []*Machine, top *fragment) {
	if len(machines) == 1 {
		machines[0].Primary = true
		return
	}
	found := ""
	for _, m := range machines {
		sub := top.subs[m.Name]
		if sub == nil || !sub.primary.Or(false) {
			continue
		}
		if found != "" {
			d.warnf(sub.primary.Pos, "machines %q and %q are both primary; %q is used", found, m.Name, found)
			continue
		}
		found, m.Primary = m.Name, true
	}
}

// file checks the requirements of a file and decodes its configure blocks.
func (d *decoder) file(f *source.File, layer, vagrantVersion string) []*fragment {
	d.diags = append(d.diags, f.Warnings...)
	for _, r := range f.Requirements {
		d.require(r, vagrantVersion)
	}
	where := inTop
	d.fromBox = layer == LayerBox
	if d.fromBox {
		where = inBox
	}
	frags := make([]*fragment, 0, len(f.Configs))
	for _, nodes := range f.Configs {
		frags = append(frags, d.block(nodes, where))
	}
	return frags
}

func (d *decoder) require(r source.Requirement, vagrantVersion string) {
	req, err := version.ParseRequirement(r.Constraints...)
	if err != nil {
		d.errorf(r.Pos, "bad version requirement: %v", err)
		return
	}
	if vagrantVersion == "" {
		d.warnf(r.Pos, "the version requirement %q was not checked: no version to compare with", r.Constraints)
		return
	}
	v, err := version.Parse(vagrantVersion)
	if err != nil {
		d.errorf(r.Pos, "cannot compare with version %q: %v", vagrantVersion, err)
		return
	}
	if !req.Check(v) {
		d.errorf(r.Pos, "this configuration requires Vagrant %q; this is compatible with %s", r.Constraints, vagrantVersion)
	}
}

type boxKey struct{ box, version, architecture string }

// layered adds the box layer and the provider overrides to base. It starts over
// when one of them changes the box, as Vagrant does.
func (d *decoder) layered(base []*fragment, opts Options, boxes map[boxKey][]*fragment) *fragment {
	current := merged(base)
	for changes := 0; ; changes++ {
		vm := &current.cfg.VM
		box, ver := vm.Box.V, vm.BoxVersion.V
		layers := base
		if box != "" && opts.BoxLayer != nil && !opts.PluginTypes.boxless(opts.Provider) {
			found := d.boxLayer(boxKey{box, versionList(ver), vm.BoxArchitecture.Or("auto")}, opts, boxes, vm.Box.Pos)
			if len(found) > 0 && !vm.IgnoreBoxVagrantfile.V {
				layers = append(slices.Clone(found), base...)
				current = merged(layers)
			}
		}
		if overrides := current.overrides[opts.Provider]; len(overrides) > 0 {
			current = merged(append(slices.Clone(layers), overrides...))
		}
		if current.cfg.VM.Box.V == box && current.cfg.VM.BoxVersion.V == ver {
			return current
		}
		if changes == maxBoxChanges {
			d.errorf(current.cfg.VM.Box.Pos, "the box and override layers keep changing vm.box or vm.box_version")
			return current
		}
	}
}

func (d *decoder) boxLayer(k boxKey, opts Options, boxes map[boxKey][]*fragment, pos source.Pos) []*fragment {
	if found, ok := boxes[k]; ok {
		return found
	}
	var found []*fragment
	file, err := opts.BoxLayer(k.box, k.version, k.architecture, opts.Provider)
	switch {
	case err != nil:
		if diags, ok := errors.AsType[source.Diagnostics](err); ok {
			d.diags = append(d.diags, diags...)
		} else {
			d.errorf(pos, "cannot load the Vagrantfile of box %q: %v", k.box, err)
		}
	case file != nil:
		found = d.file(file, LayerBox, opts.VagrantVersion)
	}
	boxes[k] = found
	return found
}

// unique drops repeated items, keeping the first of each.
func unique[T any](items []T) []T {
	seen := map[string]bool{}
	var out []T
	for _, x := range items {
		k := fmt.Sprintf("%#v", x)
		if !seen[k] {
			seen[k] = true
			out = append(out, x)
		}
	}
	return out
}

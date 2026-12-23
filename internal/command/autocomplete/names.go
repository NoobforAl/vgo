// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package autocomplete

import (
	"slices"
	"strings"
	"unicode"

	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/load"
	installer "github.com/NoobforAl/vgo/internal/install"
	"github.com/NoobforAl/vgo/internal/state"
)

// names finds the words of each cli.Source. It only reads files: it starts no
// program and no plugin. What cannot be read, such as a broken project, offers
// nothing and says nothing.
type names struct {
	inv      *cli.Invocation
	from     Sources
	commands []cli.Command
}

// values returns the words for v. args are the arguments before it.
func (n names) values(v cli.Values, args []string) offer {
	if v.From == cli.Files {
		return offer{files: true}
	}
	var o offer
	add := func(word, desc string) {
		// vgo would take such a name for an option.
		if strings.HasPrefix(word, "-") {
			return
		}
		if !slices.ContainsFunc(o.items, func(i item) bool { return i.word == word }) {
			o.items = append(o.items, item{word, desc})
		}
	}
	for _, word := range v.Fixed {
		add(word, "")
	}
	switch v.From {
	case cli.Free, cli.Files:
	case cli.Commands:
		o.items = commandItems(n.commands)
	case cli.Machines:
		env, _ := n.project()
		for _, m := range env.Machines {
			// Naming a machine twice says nothing more.
			if !slices.Contains(args, m.Name) {
				add(m.Name, "machine")
			}
		}
	case cli.MachinesOrSnapshots:
		env, root := n.project()
		for _, m := range env.Machines {
			add(m.Name, "machine")
		}
		// Without a machine the command acts on all of them.
		for _, name := range n.snapshots(env, root, "") {
			add(name, "snapshot")
		}
	case cli.Snapshots:
		if len(args) == 0 {
			break
		}
		env, root := n.project()
		for _, name := range n.snapshots(env, root, args[0]) {
			add(name, "snapshot")
		}
	case cli.Pushes:
		env, _ := n.project()
		for _, p := range env.Pushes {
			add(p.Name, "push")
		}
	case cli.Boxes:
		for _, b := range n.boxes() {
			add(b.Name, "box")
		}
	case cli.BoxProviders:
		for _, b := range n.boxes(args...) {
			add(b.Provider, "provider")
		}
	case cli.BoxVersions:
		for _, b := range n.boxes(args...) {
			add(b.Version, "version")
		}
	case cli.InstalledPlugins:
		plugins, _, err := n.from.Plugins.List()
		if err != nil {
			break
		}
		for _, p := range plugins {
			add(p.Name, "plugin")
		}
	case cli.Providers:
		for _, d := range n.from.Registry.Providers() {
			add(d.Name, "provider")
		}
	case cli.Tools:
		for _, t := range installer.Tools() {
			add(t.Name, t.Summary)
		}
	case cli.Shells:
		for _, s := range shells {
			add(s.name, s.title+" completion script")
		}
	}
	return o
}

// project reads the project of the working directory and learns its secrets. It
// also returns the directory of the project.
func (n names) project() (*config.Environment, string) {
	loaded, err := load.Load(n.inv.Platform, n.inv.PluginTypes)
	if loaded != nil {
		for _, value := range loaded.Sensitive {
			n.inv.Scrubber.Add(value)
		}
	}
	if err != nil || loaded == nil || loaded.Env == nil {
		return &config.Environment{}, ""
	}
	return loaded.Env, loaded.Root
}

// snapshots returns the snapshots of the machine, or those that every machine of
// the project has if machine is "".
func (n names) snapshots(env *config.Environment, root, machine string) []string {
	if root == "" {
		return nil
	}
	project, err := state.NewProject(n.inv.Platform, root)
	if err != nil {
		return nil
	}
	refs, err := project.Machines()
	if err != nil {
		return nil
	}
	of := func(name string) []string {
		var out []string
		for _, ref := range refs {
			if ref.Name != name {
				continue
			}
			provider, ok := n.from.Registry.Provider(ref.Provider)
			if !ok || provider.SnapshotNames == nil {
				continue
			}
			data, err := project.Machine(ref.Name, ref.Provider)
			if err != nil {
				continue
			}
			if id, err := data.ID(); err == nil && id != "" {
				out = append(out, provider.SnapshotNames(id)...)
			}
		}
		return out
	}

	var common []string
	first := true
	for _, m := range env.Machines {
		if machine != "" && m.Name != machine {
			continue
		}
		found := of(m.Name)
		if first {
			common, first = found, false
			continue
		}
		common = slices.DeleteFunc(common, func(s string) bool { return !slices.Contains(found, s) })
	}
	return common
}

// boxes returns the installed boxes, only those of a name and a provider if
// they are given.
func (n names) boxes(filter ...string) []box.Box {
	home, err := state.NewHome(n.inv.Platform)
	if err != nil {
		return nil
	}
	boxes, _, err := box.New(box.Options{Home: home, Platform: n.inv.Platform}).List()
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(boxes, func(b box.Box) bool {
		return len(filter) > 0 && b.Name != filter[0] || len(filter) > 1 && b.Provider != filter[1]
	})
}

// safe leaves out words that must not reach a shell or a terminal, and cleans
// the descriptions. Projects, boxes and plugins choose these texts. A control
// character could end the line of the answer or steer the terminal. Every other
// character is quoted by the script of the shell. A name with a secret in it is
// not shown anywhere else either.
func (n names) safe(items []item) []item {
	var out []item
	for _, i := range items {
		if !printable(i.word) || n.inv.Scrubber.Scrub(i.word) != i.word {
			continue
		}
		i.desc = strings.Join(strings.FieldsFunc(i.desc, func(r rune) bool {
			return !unicode.IsPrint(r) || r == ' '
		}), " ")
		out = append(out, i)
	}
	return out
}

// printable reports whether the word is not empty and has only characters that
// can be seen, or spaces.
func printable(word string) bool {
	return word != "" && !strings.ContainsRune(word, unicode.ReplacementChar) &&
		!strings.ContainsFunc(word, func(r rune) bool { return !unicode.IsPrint(r) })
}

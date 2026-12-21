// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package autocomplete

import (
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/cli"
)

// item is one word a shell may offer, with the text shown next to it.
type item struct {
	word, desc string
}

// node is what may follow a list of words. path is those words, joined by
// spaces: "" is right after "vgo", "autocomplete install" after those two.
type node struct {
	path  string
	words []item
	flags []item
}

// model is everything a completion script knows. Every script is made from it,
// so the shells cannot offer different things.
type model struct {
	global []item // flags every command takes
	nodes  []node
}

// globalFlags are the flags cli.ParseGlobal takes. A test checks that it takes
// each of them.
var globalFlags = []item{
	{"--color", "Enable color output"},
	{"--no-color", "Disable color output"},
	{"--machine-readable", "Enable machine readable output"},
	{"--debug", "Enable debug output"},
	{"--timestamp", "Enable timestamps on log output"},
	{"--debug-timestamp", "Enable debug output with timestamps"},
	{"--no-tty", "Enable non-interactive output"},
	{"--no-progress", "Turn off progress bars"},
	{"--log-file", "Write log output to a file"},
	{"--version", "Print the version and exit"},
	{"--help", "Print this help"},
}

// logFileFlag takes a file name as the next word.
const logFileFlag = "--log-file"

// newModel builds the model from the command table. A command that does not
// work, or whose name starts with "_", is not offered.
func newModel(commands []cli.Command) model {
	var top []item
	for _, c := range commands {
		if c.Run == nil || strings.HasPrefix(c.Name, "_") {
			continue
		}
		top = append(top, item{c.Name, c.Synopsis})
		for _, alias := range c.Aliases {
			top = append(top, item{alias, c.Synopsis})
		}
	}
	slices.SortFunc(top, func(a, b item) int { return strings.Compare(a.word, b.word) })

	nodes := []node{{path: "", words: top}}
	if slices.ContainsFunc(top, func(i item) bool { return i.word == "help" }) {
		nodes = append(nodes, node{path: "help", words: top})
	}
	if slices.ContainsFunc(top, func(i item) bool { return i.word == name }) {
		nodes = append(nodes, ownNodes()...)
	}
	return model{global: globalFlags, nodes: nodes}
}

// ownNodes are the subcommands and flags of "vgo autocomplete".
func ownNodes() []node {
	var installs, removes, names []item
	for _, s := range shells {
		installs = append(installs, item{"--" + s.name, flagHelp("Install", s)})
		removes = append(removes, item{"--" + s.name, flagHelp("Remove", s)})
		names = append(names, item{s.name, s.title + " completion script"})
	}
	return []node{
		{path: name, words: []item{
			{"install", "Install completion in shell profiles"},
			{"script", "Print the completion script of a shell"},
			{"uninstall", "Remove completion from shell profiles"},
		}},
		{path: name + " install", flags: installs},
		{path: name + " script", words: names},
		{path: name + " uninstall", flags: removes},
	}
}

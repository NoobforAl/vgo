// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package autocomplete

import (
	"context"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
)

// item is one word a shell may offer, with the text shown next to it.
type item struct {
	word, desc string
}

// offer is what fits at the end of a command line. files says that the shell
// completes file names there.
type offer struct {
	items []item
	files bool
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

// line is a command line read up to the word being completed.
type line struct {
	command *cli.Command
	about   cli.Completion // of the command, then of its subcommand
	options *pflag.FlagSet // nil until a command that has them is known
	args    []string       // the arguments of the command or subcommand
	pending string         // the long name of the option that needs the next word
	unknown bool           // vgo cannot say what the arguments are
	passed  bool           // the words after "--" are for another program
}

// complete returns what fits in place of the last of words, which are those
// after "vgo".
func complete(ctx context.Context, inv *cli.Invocation, from Sources, words []string) offer {
	if len(words) == 0 {
		return offer{}
	}
	before, current := words[:len(words)-1], words[len(words)-1]
	commands := offered(from.Commands())

	var l line
	for _, w := range before {
		l.read(ctx, inv, commands, w)
	}
	n := names{inv: inv, from: from, commands: commands}
	switch {
	case l.pending != "":
		return n.values(l.flag(l.pending), nil)
	case l.passed:
		return offer{files: true}
	case strings.HasPrefix(current, "-"):
		if flag, _, ok := strings.Cut(current, "="); ok {
			o := n.values(l.flag(strings.TrimPrefix(flag, "--")), nil)
			for i := range o.items {
				o.items[i].word = flag + "=" + o.items[i].word
			}
			return o
		}
		return offer{items: append(l.flags(), globalFlags...)}
	case l.unknown:
		return offer{files: true}
	case l.command == nil:
		return offer{items: commandItems(commands)}
	case len(l.about.Subs) > 0:
		var o offer
		for _, s := range l.about.Subs {
			o.items = append(o.items, item{s.Name, s.Synopsis})
		}
		return o
	}
	at := len(l.args)
	if l.about.Repeat {
		at = min(at, len(l.about.Args)-1)
	}
	if at >= len(l.about.Args) {
		return offer{}
	}
	return n.values(l.about.Args[at], l.args)
}

// read takes the next word before the one being completed.
func (l *line) read(ctx context.Context, inv *cli.Invocation, commands []cli.Command, word string) {
	switch {
	case l.pending != "":
		l.pending = ""
	case l.passed:
	case word == "--":
		// Before the command it means nothing.
		l.passed = l.command != nil
	case word == logFileFlag:
		l.pending = strings.TrimPrefix(logFileFlag, "--")
	case strings.HasPrefix(word, "-"):
		l.pending = l.needsValue(word)
	case l.unknown:
	case l.command == nil:
		c, ok := findCommand(commands, word)
		if !ok || c.Completion == nil {
			// An alias of the user, or a command of a plugin.
			l.command, l.unknown = &c, true
			return
		}
		l.command, l.about = &c, *c.Completion
		if len(l.about.Subs) == 0 {
			l.options = cli.Options(ctx, *inv, c, "")
		}
	case len(l.about.Subs) > 0:
		i := slices.IndexFunc(l.about.Subs, func(s cli.Subcommand) bool { return s.Name == word })
		if i < 0 {
			l.unknown = true
			return
		}
		l.about = l.about.Subs[i].Completion
		l.options = cli.Options(ctx, *inv, *l.command, word)
	default:
		l.args = append(l.args, word)
	}
}

// needsValue returns the long name of the option in word that takes the next
// word as its value, or "".
func (l *line) needsValue(word string) string {
	if l.options == nil || strings.Contains(word, "=") {
		return ""
	}
	if long, ok := strings.CutPrefix(word, "--"); ok {
		if f := l.options.Lookup(long); f != nil && f.NoOptDefVal == "" {
			return f.Name
		}
		return ""
	}
	// In "-fc" the last one may take a value. In "-cx" the value is "x".
	short := word[1:]
	for i := range len(short) {
		if short[i] >= 0x80 {
			return ""
		}
		f := l.options.ShorthandLookup(short[i : i+1])
		if f == nil {
			return ""
		}
		if f.NoOptDefVal == "" {
			if i == len(short)-1 {
				return f.Name
			}
			return ""
		}
	}
	return ""
}

// flag is what the value of an option can be.
func (l *line) flag(name string) cli.Values {
	if "--"+name == logFileFlag {
		return cli.Values{From: cli.Files}
	}
	return l.about.Flags[name]
}

// flags are the options of the command, without the global ones.
func (l *line) flags() []item {
	if l.options == nil {
		return nil
	}
	var out []item
	l.options.VisitAll(func(f *pflag.Flag) {
		if f.Name == "help" || slices.Contains(l.about.Without, f.Name) {
			return
		}
		_, usage := pflag.UnquoteUsage(f)
		if f.Hidden {
			// The other half of "--[no-]name"; no other option is hidden.
			positive, ok := strings.CutPrefix(f.Name, "no-")
			if !ok || l.options.Lookup(positive) == nil {
				return
			}
			usage = "Turn off --" + positive
		}
		out = append(out, item{"--" + f.Name, usage})
	})
	return out
}

// offered leaves out a command that does not work, or whose name starts with
// "_".
func offered(commands []cli.Command) []cli.Command {
	return slices.DeleteFunc(slices.Clone(commands), func(c cli.Command) bool {
		return c.Run == nil || strings.HasPrefix(c.Name, "_")
	})
}

func findCommand(commands []cli.Command, name string) (cli.Command, bool) {
	for _, c := range commands {
		if c.Name == name || slices.Contains(c.Aliases, name) {
			return c, true
		}
	}
	return cli.Command{}, false
}

// commandItems are the names and aliases of the commands.
func commandItems(commands []cli.Command) []item {
	var out []item
	for _, c := range commands {
		out = append(out, item{c.Name, c.Synopsis})
		for _, alias := range c.Aliases {
			out = append(out, item{alias, c.Synopsis})
		}
	}
	slices.SortFunc(out, func(a, b item) int { return strings.Compare(a.word, b.word) })
	return out
}

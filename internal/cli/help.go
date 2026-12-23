// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/ui"
)

const usageHead = `Usage: vgo [options] <command> [<args>]

        --[no-]color                 Enable or disable color output
        --machine-readable           Enable machine readable output
        --debug                      Enable debug output
        --timestamp                  Enable timestamps on log output
        --debug-timestamp            Enable debug output with timestamps
        --no-tty                     Enable non-interactive output
        --no-progress                Turn off progress bars
        --log-file <path>            Write log output to a file

    -v, --version                    Print the version and exit.
    -h, --help                       Print this help.

Common commands:
`

const usageFoot = "\n\nFor help on any individual command run `vgo COMMAND -h`\n" +
	"\n" +
	"Additional subcommands are available, but are either more advanced\n" +
	"or not commonly used. To see all subcommands, run the command\n" +
	"`vgo list-commands`."

// listing returns the names to list and one aligned line for each.
func (a *App) listing(primaryOnly bool) (names, lines []string) {
	longest := 0
	for _, name := range a.names() {
		if primaryOnly && !a.commands[name].Primary {
			continue
		}
		names = append(names, name)
		longest = max(longest, len(name))
	}
	for _, name := range names {
		c := a.commands[name]
		// A command that does not work must not look as if it does.
		var mark string
		switch {
		case c.Unsupported != "":
			mark = "(not supported)"
		case c.Run == nil:
			mark = "(not yet)"
		}
		text := strings.TrimSpace(c.Synopsis + " " + mark)
		lines = append(lines, strings.TrimRight(fmt.Sprintf("%-*s %s", longest+2, name, text), " "))
	}
	return names, lines
}

// usage is the top-level help text.
func (a *App) usage() string {
	_, lines := a.listing(true)
	return usageHead + "     " + strings.Join(lines, "\n     ") + usageFoot
}

// help prints the top-level help.
func (a *App) help(u ui.UI) {
	names, _ := a.listing(true)
	for _, name := range names {
		u.Machine("cli-command", name)
	}
	u.Info(a.usage())
}

// runHelp is "vgo help [command]", which is "vgo command -h".
func (a *App) runHelp(ctx context.Context, inv *Invocation) (int, error) {
	if inv.describe != nil { // it has no options, and "-h" is that of vgo itself
		return 0, nil
	}
	if len(inv.Args) == 0 {
		a.help(inv.UI)
		return 1, nil
	}
	name := inv.Args[0]
	if _, ok := a.lookup(name); !ok && !strings.HasPrefix(name, "-") {
		aliases, err := loadAliases(inv.Platform)
		if err != nil {
			return 1, err
		}
		// Adding "-h" to a shell alias would run it, so show it instead.
		if value := aliases[name]; strings.HasPrefix(value, "!") {
			inv.UI.Output("`vgo " + name + "` is an alias for: " + value)
			return 0, nil
		}
	}
	return a.dispatch(ctx, *inv, []string{name, "-h"}), nil
}

func (a *App) runListCommands(_ context.Context, inv *Invocation) (int, error) {
	fs := pflag.NewFlagSet("list-commands", pflag.ContinueOnError)
	if _, done, err := inv.Parse(fs, "Usage: vgo list-commands"); done || err != nil {
		return 0, err
	}
	names, lines := a.listing(false)
	for _, name := range names {
		inv.UI.Machine("cli-command", name)
	}
	inv.UI.Info("Below is a listing of all available vgo commands and a brief\n" +
		"description of what they do.\n\n" + strings.Join(lines, "\n"))
	return 0, nil
}

func runVersion(_ context.Context, inv *Invocation) (int, error) {
	fs := pflag.NewFlagSet("version", pflag.ContinueOnError)
	if _, done, err := inv.Parse(fs, "Usage: vgo version"); done || err != nil {
		return 0, err
	}
	inv.UI.Output("Installed Version: " + inv.Version)
	inv.UI.Machine("version-installed", inv.Version)
	return 0, nil
}

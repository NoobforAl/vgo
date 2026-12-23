// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/ui"
)

const interruptMessage = "Exiting due to interrupt."

// App is the command table and the router over it.
type App struct {
	commands map[string]Command
}

// NewApp returns the built-in commands. Each command in extra replaces the
// built-in of the same name, or is added. A replacement without aliases keeps
// the built-in ones, and so does one without a Completion.
func NewApp(extra ...Command) *App {
	a := &App{commands: make(map[string]Command)}
	described := completions()
	for _, c := range a.builtins() {
		c.Completion = described[c.Name]
		a.commands[c.Name] = c
	}
	for _, c := range extra {
		if c.Aliases == nil {
			c.Aliases = a.commands[c.Name].Aliases
		}
		if c.Completion == nil {
			c.Completion = a.commands[c.Name].Completion
		}
		a.commands[c.Name] = c
	}
	return a
}

// Add adds a command unless its name or one of its aliases is taken by a command
// or an alias, and reports whether it did. It is how commands of plugins come in:
// they must never replace a built-in one.
func (a *App) Add(c Command) bool {
	for _, name := range append([]string{c.Name}, c.Aliases...) {
		if _, taken := a.lookup(name); taken {
			return false
		}
	}
	a.commands[c.Name] = c
	return true
}

// IsBuiltin reports whether name is a command of vgo or an alias of one.
func IsBuiltin(name string) bool {
	_, ok := NewApp().lookup(name)
	return ok
}

// Run runs the command line that ParseGlobal returned and gives the exit status.
// base supplies everything in the Invocation except Args; base.UI is required.
func (a *App) Run(ctx context.Context, g Globals, args []string, base Invocation) int {
	inv := base
	inv.Args, inv.expanded = nil, nil
	if inv.Log == nil {
		inv.Log = slog.New(slog.DiscardHandler)
	}
	if inv.Progress == nil {
		inv.Progress = ui.Discard
	}

	if g.Version {
		inv.UI.Output("vgo " + inv.Version)
		return 0
	}
	if g.Help {
		a.help(inv.UI)
		return 0
	}

	status := 1
	if ctx.Err() == nil {
		status = a.dispatch(ctx, inv, args)
	}
	if ctx.Err() != nil {
		inv.UI.Info(interruptMessage)
		return 1
	}
	return status
}

// dispatch runs one command line. Aliases and "help" call it again with a copy of
// the Invocation, which carries the aliases already expanded.
func (a *App) dispatch(ctx context.Context, inv Invocation, args []string) int {
	log := inv.Log.With("logger", "vagrant::cli")
	log.Info(fmt.Sprintf("CLI: %q", args))

	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "-h", "--help":
			a.help(inv.UI)
			return 0
		case "--":
			args = args[1:]
		default:
			return fail(ctx, inv.UI, ErrInvalidOptions.With("help", a.usage()))
		}
	}
	if len(args) == 0 {
		a.help(inv.UI)
		return 1
	}

	name, rest := args[0], args[1:]
	cmd, ok := a.lookup(name)
	if !ok {
		return a.runAlias(ctx, inv, name, rest)
	}
	inv.Args = slices.Clone(rest)
	if cmd.Run == nil {
		return unavailable(ctx, &inv, cmd)
	}

	log.Debug(fmt.Sprintf("Invoking command: %s %q", cmd.Name, rest))
	if cmd.StopsSafely && inv.StopSafely != nil {
		inv.StopSafely()
	}
	status, err := cmd.Run(ctx, &inv)
	if err != nil {
		return fail(ctx, inv.UI, err)
	}
	return status
}

// Commands returns every command, plugin ones included, sorted by name. Shell
// completion is made from it.
func (a *App) Commands() []Command {
	names := a.names()
	out := make([]Command, 0, len(names))
	for _, name := range names {
		out = append(out, a.commands[name])
	}
	return out
}

// names returns the command names in order.
func (a *App) names() []string {
	return slices.Sorted(maps.Keys(a.commands))
}

// lookup finds a command by name, then by alias.
func (a *App) lookup(name string) (Command, bool) {
	if c, ok := a.commands[name]; ok {
		return c, true
	}
	for _, n := range a.names() {
		if c := a.commands[n]; slices.Contains(c.Aliases, name) {
			return c, true
		}
	}
	return Command{}, false
}

// fail reports err and returns its exit status. An error caused by the
// cancellation of ctx is left to Run, which prints the interrupt message. One of a
// feature that vgo does not have yet ends the program with a panic.
func fail(ctx context.Context, u ui.UI, err error) int {
	if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return 1
	}
	u.Error(err.Error())
	u.Machine("error-exit", apperr.Class(err), err.Error())
	panicIfNotImplemented(err)
	return apperr.ExitCode(err)
}

// unavailable handles a command that has no Run. It fails unless help was asked
// for.
func unavailable(ctx context.Context, inv *Invocation, cmd Command) int {
	err := unavailableError(cmd)
	if !wantsHelp(inv.Args) {
		return fail(ctx, inv.UI, err)
	}
	parts := []string{"Usage: vgo " + cmd.Name + " [<args>]"}
	if cmd.Synopsis != "" {
		parts = append(parts, cmd.Synopsis)
	}
	inv.UI.Output(strings.Join(append(parts, err.Error()), "\n\n"))
	return 0
}

func unavailableError(cmd Command) *apperr.Error {
	if cmd.Unsupported != "" {
		return apperr.New(apperr.CodeNotImplemented, "The `vgo %{command}` command is not implemented yet: %{reason}").
			With("command", cmd.Name).With("reason", cmd.Unsupported)
	}
	message := "The `vgo %{command}` command is not implemented yet."
	if cmd.Phase > 0 {
		message += " It is planned for phase %{phase}."
	}
	return apperr.New(apperr.CodeNotImplemented, message).
		With("command", cmd.Name).With("phase", cmd.Phase)
}

// wantsHelp reports whether "-h" or "--help" comes before any "--".
func wantsHelp(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "--":
			return false
		case "-h", "--help":
			return true
		}
	}
	return false
}

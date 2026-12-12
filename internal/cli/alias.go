// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/state"
)

const (
	// aliasStackVar lists, separated by spaces, the shell aliases that lead to
	// this process. It stops an alias that runs itself from forking for ever.
	aliasStackVar = "VGO_ALIAS_STACK"
	// aliasLineVar carries a shell alias with quotes to cmd.exe.
	aliasLineVar = "VGO_ALIAS_LINE"
)

var errAliasInvalid = apperr.New("alias_invalid_error",
	"The defined alias is not valid. Please review the information below\n"+
		"to help resolve the issue:\n\nAlias: %{alias}\nMessage: %{message}").
	WithClass("Vagrant::Errors::AliasInvalidError")

// loadAliases reads the aliases file. A missing file has no aliases.
func loadAliases(p platform.Platform) (map[string]string, error) {
	path := p.Getenv("VAGRANT_ALIAS_FILE")
	if path == "" {
		home, _, err := state.HomeDir(p)
		if err != nil {
			return nil, fmt.Errorf("finding the aliases file: %w", err)
		}
		path = filepath.Join(home, "aliases")
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		return nil, nil
	}
	data, err := os.ReadFile(path) //nolint:gosec // the user chooses this file
	if err != nil {
		return nil, fmt.Errorf("reading the aliases file: %w", err)
	}
	return parseAliases(string(data))
}

// parseAliases reads "name = command" lines. "#" starts a comment line, lines
// without a command are ignored, and the last definition of a name wins.
func parseAliases(data string) (map[string]string, error) {
	aliases := make(map[string]string)
	// Windows editors may start the file with a byte order mark.
	for line := range strings.Lines(strings.TrimPrefix(data, "\ufeff")) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			continue
		}
		name, value, _ := strings.Cut(line, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if strings.ContainsFunc(name, unicode.IsSpace) {
			return nil, errAliasInvalid.With("alias", line).
				With("message", "Alias keywords must not contain any whitespace.")
		}
		if name != "" && value != "" {
			aliases[name] = value
		}
	}
	return aliases, nil
}

// runAlias runs name, which is not a command, as an alias. An unknown name gets
// the top-level help.
func (a *App) runAlias(ctx context.Context, inv Invocation, name string, args []string) int {
	aliases, err := loadAliases(inv.Platform)
	if err != nil {
		return fail(ctx, inv.UI, err)
	}
	value, ok := aliases[name]
	if !ok {
		a.help(inv.UI)
		return 1
	}

	line, shell := strings.CutPrefix(value, "!")
	stack := inv.expanded
	if shell {
		stack = strings.Fields(inv.Platform.Getenv(aliasStackVar))
	}
	if slices.Contains(stack, name) {
		return fail(ctx, inv.UI, errAliasInvalid.With("alias", name+" = "+value).
			With("message", "The alias runs itself."))
	}
	stack = append(slices.Clip(stack), name)

	if shell {
		return runShell(ctx, inv, line, args, stack)
	}
	inv.expanded = stack
	return a.dispatch(ctx, inv, append(strings.Fields(value), args...))
}

// runShell runs a "!" alias with the user's arguments through the shell, on the
// terminal, and returns its exit status.
func runShell(ctx context.Context, inv Invocation, line string, args, stack []string) int {
	line = strings.TrimSpace(line + " " + strings.Join(args, " "))
	c := process.Command{
		Path:   "sh",
		Args:   []string{"-c", line},
		Env:    []string{aliasStackVar + "=" + strings.Join(stack, " ")},
		Stdin:  inv.Stdin,
		Stdout: inv.Stdout,
		Stderr: inv.Stderr,
	}
	if inv.Platform.OS == "windows" {
		c.Path, c.Args = "cmd", []string{"/C", line}
		if strings.Contains(line, `"`) {
			// os/exec escapes quotes in a way cmd.exe does not understand. cmd
			// expands a variable before it parses the line, so through one the
			// quotes arrive as written.
			c.Args = []string{"/C", "%" + aliasLineVar + "%"}
			c.Env = append(c.Env, aliasLineVar+"="+line)
		}
	}
	res, err := inv.Runner.Run(ctx, c)
	if err != nil {
		return fail(ctx, inv.UI, fmt.Errorf("running the alias: %w", err))
	}
	if res.ExitCode < 0 { // ended by a signal
		return 1
	}
	return res.ExitCode
}

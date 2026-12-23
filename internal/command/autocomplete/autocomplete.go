// Package autocomplete implements "vgo autocomplete": shell completion for
// bash, zsh, fish and PowerShell.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package autocomplete

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/pluginstore"
)

const name = "autocomplete"

const usage = "Usage: vgo autocomplete <subcommand>\n" +
	"\n" +
	"Available subcommands:\n" +
	"     install\n" +
	"     script\n" +
	"     uninstall\n" +
	"\n" +
	"For help on any individual subcommand run `vgo autocomplete <subcommand> -h`"

var (
	installUsage = "Usage: vgo autocomplete install [-h] [options]\n\n" +
		"Without options, every shell whose profile exists gets completion.\n\n" +
		"Available shells: " + shellNames()
	uninstallUsage = "Usage: vgo autocomplete uninstall [-h] [options]\n\n" +
		"Without options, the completion is removed from every shell profile.\n\n" +
		"Available shells: " + shellNames()
	scriptUsage = "Usage: vgo autocomplete script [-h] <shell>\n\n" +
		"Prints the completion script. The profile line that install adds runs it.\n\n" +
		"Available shells: " + shellNames()
)

var errNotInstalled = apperr.New("autocomplete_not_installed",
	"Autocomplete not installed. %{reason}")

var errProfile = apperr.New("autocomplete_profile",
	"The shell profile %{path} was not changed: %{reason}")

// Sources are where the words that completion offers come from.
type Sources struct {
	// Commands gives the command table when completion runs, so plugin commands
	// are in it.
	Commands func() []cli.Command
	Registry core.Registry
	Plugins  *pluginstore.Store
}

// Command returns "vgo autocomplete".
func Command(from Sources) cli.Command {
	return cli.Command{
		Name:     name,
		Synopsis: "manages autocomplete installation on host",
		Primary:  true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, from)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, from Sources) (int, error) {
	at := slices.IndexFunc(inv.Args, func(a string) bool { return !strings.HasPrefix(a, "-") })
	own := inv.Args
	if at >= 0 {
		own = inv.Args[:at]
	}
	if slices.Contains(own, "-h") || slices.Contains(own, "--help") {
		inv.UI.Output(usage)
		return 0, nil
	}
	if len(own) > 0 {
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}
	if at < 0 {
		return 1, project.ErrInvalidUsage.With("help", usage)
	}
	rest := *inv
	rest.Args = inv.Args[at+1:]
	switch inv.Args[at] {
	case "install":
		return install(ctx, &rest)
	case "uninstall":
		return uninstall(ctx, &rest)
	case "script":
		return script(&rest)
	case helperName:
		return answer(ctx, &rest, from)
	}
	return 1, project.ErrInvalidUsage.With("help", usage)
}

// script prints the completion script of one shell to standard output, as it
// is, for the shell to run.
func script(inv *cli.Invocation) (int, error) {
	args, done, err := inv.Parse(pflag.NewFlagSet("script", pflag.ContinueOnError), scriptUsage)
	if err != nil || done {
		return exit(err), err
	}
	if len(args) != 1 {
		return 1, project.ErrInvalidUsage.With("help", scriptUsage)
	}
	s, ok := findShell(args[0])
	if !ok {
		return 1, project.ErrInvalidUsage.With("help", fmt.Sprintf("Unknown shell %q.\n\n%s", args[0], scriptUsage))
	}
	if _, err := io.WriteString(inv.Stdout, s.script); err != nil {
		return 1, fmt.Errorf("write the completion script: %w", err)
	}
	return 0, nil
}

// chosen parses the shell flags. explicit is false when none was given: then
// every shell is meant.
func chosen(inv *cli.Invocation, flagSet, verb, help string) (list []shell, explicit, done bool, err error) {
	fs := pflag.NewFlagSet(flagSet, pflag.ContinueOnError)
	picked := make([]*bool, len(shells))
	for i, s := range shells {
		picked[i] = fs.BoolP(s.name, s.short, false, flagHelp(verb, s))
	}
	args, done, err := inv.Parse(fs, help)
	if err != nil || done {
		return nil, false, done, err //nolint:wrapcheck // already a message for the user
	}
	if len(args) > 0 {
		return nil, false, false, project.ErrInvalidUsage.With("help", help)
	}
	for i, s := range shells {
		if *picked[i] {
			list = append(list, s)
		}
	}
	if len(list) == 0 {
		return shells, false, false, nil
	}
	return list, true, false, nil
}

func install(ctx context.Context, inv *cli.Invocation) (int, error) {
	list, explicit, done, err := chosen(inv, "install", "Install", installUsage)
	if err != nil || done {
		return exit(err), err
	}
	// failed are the named shells that got no profile.
	var written, already, failed []string
	for _, s := range list {
		ts, err := targets(ctx, inv, s)
		if err != nil {
			return 1, err
		}
		if len(ts) == 0 && explicit {
			inv.UI.Error(s.title + " was not found (looked for pwsh and powershell).")
		}
		done := false
		for _, t := range ts {
			path, state, err := installOne(t, explicit)
			switch {
			case err != nil:
				return 1, err
			case state == stateSkipped && t.skip != "":
				inv.UI.Warn(t.skip)
			case state == stateWritten:
				written, done = append(written, path), true
			case state == stateAlready:
				already, done = append(already, path), true
			}
		}
		if explicit && !done {
			failed = append(failed, s.name)
		}
	}
	if len(written) > 0 {
		inv.UI.Info("Autocomplete installed at paths:\n- " + strings.Join(written, "\n- "))
	}
	if len(already) > 0 {
		inv.UI.Info("Autocomplete is already installed at paths:\n- " + strings.Join(already, "\n- "))
	}
	if len(written)+len(already) == 0 {
		reason := "No shell profile was found. Name a shell to create its profile, such as " +
			"\"vgo autocomplete install --powershell\"."
		if len(failed) > 0 {
			reason = notFor(failed)
		}
		return 1, errNotInstalled.With("reason", reason)
	}
	if len(written) > 0 {
		if _, err := inv.Runner.LookPath("vgo"); err != nil {
			inv.UI.Warn("vgo is not on your PATH. Completion starts working once it is.")
		}
		inv.UI.Info("Start a new shell to use it.")
	}
	if len(failed) > 0 {
		return 1, errNotInstalled.With("reason", notFor(failed))
	}
	return 0, nil
}

func notFor(shells []string) string {
	return "It was not installed for: " + strings.Join(shells, ", ") + ". See the messages above."
}

type outcome int

const (
	stateSkipped outcome = iota
	stateWritten
	stateAlready
)

// installOne adds the block to the profile of t. A profile that does not exist
// is created only when the shell was named.
func installOne(t target, explicit bool) (string, outcome, error) {
	if t.skip != "" {
		return "", stateSkipped, nil
	}
	path, content, exists, err := pick(t.candidates)
	if err != nil {
		return "", 0, err
	}
	if !exists && !explicit {
		return "", stateSkipped, nil
	}
	updated, changed, err := withBlock(content, t.shell.body)
	if err != nil {
		return "", 0, errProfile.With("path", path).With("reason", err.Error())
	}
	if !changed {
		return path, stateAlready, nil
	}
	if err := writeProfile(path, updated); err != nil {
		return "", 0, err
	}
	return path, stateWritten, nil
}

// pick returns the profile to use: the first that holds the block, else the
// first that exists, else the first.
func pick(candidates []string) (path, content string, exists bool, err error) {
	first := -1
	contents := make([]string, len(candidates))
	for i, c := range candidates {
		text, ok, err := readProfile(c)
		if err != nil {
			return "", "", false, err
		}
		if _, _, found, _ := findBlock(text); ok && found {
			return c, text, true, nil
		}
		contents[i] = text
		if ok && first < 0 {
			first = i
		}
	}
	if first < 0 {
		return candidates[0], "", false, nil
	}
	return candidates[first], contents[first], true, nil
}

func uninstall(ctx context.Context, inv *cli.Invocation) (int, error) {
	list, _, done, err := chosen(inv, "uninstall", "Remove", uninstallUsage)
	if err != nil || done {
		return exit(err), err
	}
	var removed []string
	for _, s := range list {
		ts, err := targets(ctx, inv, s)
		if err != nil {
			return 1, err
		}
		for _, t := range ts {
			for _, path := range t.candidates {
				content, exists, err := readProfile(path)
				if err != nil {
					return 1, err
				}
				if !exists {
					continue
				}
				updated, found, err := withoutBlock(content)
				if err != nil {
					return 1, errProfile.With("path", path).With("reason", err.Error())
				}
				if !found {
					continue
				}
				if err := writeProfile(path, updated); err != nil {
					return 1, err
				}
				removed = append(removed, path)
			}
		}
	}
	if len(removed) == 0 {
		inv.UI.Info("Autocomplete is not installed in any shell profile. Nothing was changed.")
		return 0, nil
	}
	inv.UI.Info("Autocomplete removed from paths:\n- " + strings.Join(removed, "\n- "))
	return 0, nil
}

// exit is the status for what inv.Parse returned.
func exit(err error) int {
	if err != nil {
		return 1
	}
	return 0
}

// flagHelp is the help of a shell flag, such as Vagrant's "Install bash
// autocomplete".
func flagHelp(verb string, s shell) string {
	return verb + " " + s.name + " autocomplete"
}

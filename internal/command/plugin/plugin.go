// Package plugincmd implements "vgo plugin" and runs the commands that installed
// plugins add.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package plugincmd

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/pluginstore"
	"github.com/NoobforAl/vgo/internal/scaffold"
)

const usage = `Usage: vgo plugin <command> [<args>]

Available subcommands:
     create
     install
     list
     uninstall

For help on any individual command run ` + "`vgo plugin <command> -h`"

const (
	listUsage   = "Usage: vgo plugin list"
	createUsage = "Usage: vgo plugin create <name> --type command|provisioner|synced-folder|provider [options]\n\n" +
		"Writes a plugin project into the directory <name>."
	installUsage = "Usage: vgo plugin install <directory or program>\n\n" +
		"Adds a plugin from the directory of its Go source or from a built program,\n" +
		"and replaces an installed plugin of the same name."
	uninstallUsage = "Usage: vgo plugin uninstall <name>"

	// rights is said before a plugin is run for the first time.
	rights = "A plugin is a program that runs on this computer with the rights of your\n" +
		"user. Only install a plugin if you trust its source."
	noPlugins = "No plugins installed."
)

// session is what the subcommands work with.
type session struct {
	inv      *cli.Invocation
	registry core.Registry
	store    *pluginstore.Store
}

type subcommand func(ctx context.Context, s session) (int, error)

var subcommands = map[string]subcommand{
	"create":    create,
	"install":   install,
	"list":      list,
	"uninstall": uninstall,
}

// Command returns "vgo plugin". "list" shows the providers of the registry that
// are built in.
func Command(registry core.Registry, store *pluginstore.Store) cli.Command {
	return cli.Command{
		Name:     "plugin",
		Synopsis: "manages plugins: install, uninstall, list, create",
		Primary:  true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, session{inv: inv, registry: registry, store: store})
		},
	}
}

func run(ctx context.Context, s session) (int, error) {
	// What stands before the subcommand is for "plugin" itself.
	at := slices.IndexFunc(s.inv.Args, func(a string) bool { return !strings.HasPrefix(a, "-") })
	own := s.inv.Args
	if at >= 0 {
		own = s.inv.Args[:at]
	}
	if slices.Contains(own, "-h") || slices.Contains(own, "--help") {
		s.inv.UI.Output(usage)
		return 0, nil
	}
	if len(own) > 0 {
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}
	if at < 0 || subcommands[s.inv.Args[at]] == nil {
		return 1, project.ErrInvalidUsage.With("help", usage)
	}
	name := s.inv.Args[at]
	rest := *s.inv
	rest.Args = s.inv.Args[at+1:]
	s.inv = &rest
	return subcommands[name](ctx, s)
}

// parse parses the arguments of a subcommand that takes n of them. A nil result
// with no error says that the help was printed.
func parse(s session, fs *pflag.FlagSet, banner string, n int) ([]string, error) {
	args, done, err := s.inv.Parse(fs, banner)
	if err != nil || done {
		return nil, err //nolint:wrapcheck // already a message for the user
	}
	if len(args) != n {
		return nil, project.ErrInvalidUsage.With("help", banner)
	}
	if args == nil {
		args = []string{}
	}
	return args, nil
}

// inDirectory makes a path of the command line absolute.
func inDirectory(s session, path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	dir, err := s.inv.Platform.Getwd()
	if err != nil {
		return "", fmt.Errorf("find the working directory: %w", err)
	}
	return filepath.Join(dir, path), nil
}

// oneLine keeps what a plugin says about itself to one line without control
// characters, so that it cannot disguise other output.
func oneLine(text string) string {
	text, _, _ = strings.Cut(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || (r >= 0x7f && r <= 0x9f) {
			return ' '
		}
		return r
	}, text))
}

// provides says what a plugin adds, one line for each thing, and reports the
// same as machine-readable records.
func provides(s session, p pluginstore.Plugin) []string {
	ui := s.inv.UI.Prefixed(p.Name)
	var lines []string
	add := func(label, record, name string) {
		lines = append(lines, "  - "+label+": "+name)
		ui.Machine(record, name)
	}
	for _, c := range p.Commands {
		add("command", "plugin-command", c.Name)
	}
	for _, t := range p.Provisioners {
		add("provisioner", "plugin-provisioner", t)
	}
	for _, t := range p.SyncedFolders {
		add("synced folder", "plugin-synced-folder", t)
	}
	for _, d := range p.Providers {
		add("provider", "plugin-provider", d.Type)
	}
	return lines
}

func list(_ context.Context, s session) (int, error) {
	args, err := parse(s, pflag.NewFlagSet("plugin list", pflag.ContinueOnError), listUsage, 0)
	if args == nil {
		return status(err), err
	}
	plugins, warnings, err := s.store.List()
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	for _, w := range warnings {
		s.inv.UI.Warn("Warning: " + w)
	}

	added := s.store.Providers()
	var providers []string
	for _, d := range s.registry.Providers() {
		if slices.ContainsFunc(added, func(p pluginstore.InstalledProvider) bool { return p.Type == d.Name }) {
			continue // of a plugin, which is listed below
		}
		providers = append(providers, d.Name)
		s.inv.UI.Machine("builtin-provider", d.Name)
	}
	s.inv.UI.Info("Built-in providers: " + strings.Join(providers, ", "))
	s.inv.UI.Info("")
	if len(plugins) == 0 {
		s.inv.UI.Info(noPlugins)
		return 0, nil
	}
	s.inv.UI.Info("Installed plugins:")
	for _, p := range plugins {
		version := oneLine(p.Version)
		s.inv.UI.Machine("plugin-name", p.Name)
		s.inv.UI.Prefixed(p.Name).Machine("plugin-version", version)
		title := p.Name
		if version != "" {
			title += " (" + version + ")"
		}
		s.inv.UI.Info(strings.Join(append([]string{title}, provides(s, p)...), "\n"))
	}
	return 0, nil
}

func create(_ context.Context, s session) (int, error) {
	fs := pflag.NewFlagSet("plugin create", pflag.ContinueOnError)
	kind := fs.String("type", "", "What the plugin adds: command, provisioner, synced-folder or provider")
	sdkPath := fs.String("sdk", "", "Build against this checkout of vgo, not the released module")
	args, err := parse(s, fs, createUsage, 1)
	if args == nil {
		return status(err), err
	}
	if !fs.Changed("type") {
		return 1, project.ErrInvalidUsage.With("help", createUsage)
	}
	name := args[0]
	o := scaffold.Options{Name: name, Kind: pluginstore.Kind(*kind)}
	if fs.Changed("sdk") {
		if *sdkPath == "" {
			return 1, scaffold.ErrSDK.With("path", `""`).With("reason", "no path was given")
		}
		if o.SDK, err = inDirectory(s, *sdkPath); err != nil {
			return 1, err
		}
	}
	// Before the name is made part of a path.
	if err = scaffold.Check(o); err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if o.Dir, err = inDirectory(s, name); err != nil {
		return 1, err
	}
	files, err := scaffold.Create(o)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}

	s.inv.UI.Success("Created the plugin project '" + name + "' in " + o.Dir + " with:")
	s.inv.UI.Info("  " + strings.Join(files, "\n  "))
	fetch := ""
	if o.SDK == "" {
		fetch = "\n\"go mod tidy\" fetches " + scaffold.Module + ", which has pkg/sdk."
	}
	s.inv.UI.Info("\nNext steps:\n\n  cd " + name + "\n  go mod tidy\n  go test ./...\n  vgo plugin install ." + fetch)
	return 0, nil
}

func install(ctx context.Context, s session) (int, error) {
	args, err := parse(s, pflag.NewFlagSet("plugin install", pflag.ContinueOnError), installUsage, 1)
	if args == nil {
		return status(err), err
	}
	if args[0] == "" {
		return 1, project.ErrInvalidUsage.With("help", installUsage)
	}
	source, err := inDirectory(s, args[0])
	if err != nil {
		return 1, err
	}
	s.inv.UI.Info(rights)
	s.inv.UI.Info("Installing the plugin from " + source + ". This can take a few minutes...")
	p, replaced, err := s.store.Install(ctx, source, func(line string) { s.inv.UI.Error(line) })
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	done := "Installed the plugin '" + p.Name + " (" + oneLine(p.Version) + ")'!"
	if replaced {
		done += " It replaces the one that was installed."
	}
	s.inv.UI.Success(done)
	if lines := provides(s, p); len(lines) > 0 {
		s.inv.UI.Info("It provides:\n" + strings.Join(lines, "\n"))
	}
	return 0, nil
}

func uninstall(ctx context.Context, s session) (int, error) {
	args, err := parse(s, pflag.NewFlagSet("plugin uninstall", pflag.ContinueOnError), uninstallUsage, 1)
	if args == nil {
		return status(err), err
	}
	s.inv.UI.Info("Uninstalling the '" + args[0] + "' plugin...")
	if err := s.store.Uninstall(ctx, args[0]); err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	s.inv.UI.Success("Uninstalled the plugin '" + args[0] + "'.")
	return 0, nil
}

// status is the exit status of a subcommand that stopped at its arguments.
func status(err error) int {
	if err != nil {
		return 1
	}
	return 0
}

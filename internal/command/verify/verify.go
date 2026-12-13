// Package verify implements "vgo verify".
package verify

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/state"
	checks "github.com/NoobforAl/vgo/internal/verify"
)

const usage = `Usage: vgo verify <subcommand>

Subcommands:
     project   the Vagrantfile and the project state directory
     state     the machine index and the machines it names
     box       installed boxes: vgo verify box [name]
     file      a file: vgo verify file <path> --checksum <type>:<value>`

const codeVerifyFailed apperr.Code = "verify_failed"

// ErrMismatch is returned when a check fails.
var ErrMismatch = apperr.New(codeVerifyFailed, "Verification failed with %{count} problem(s).")

var errNoChecksum = apperr.New(cli.ErrInvalidOptions.Code,
	"\"vgo verify file\" needs --checksum <type>:<value>.")

// Command returns "vgo verify".
func Command() cli.Command {
	return cli.Command{
		Name:     "verify",
		Synopsis: "checks a project, state, box or file",
		Primary:  true,
		Run:      run,
	}
}

func run(ctx context.Context, inv *cli.Invocation) (int, error) {
	fs := pflag.NewFlagSet("verify", pflag.ContinueOnError)
	checksum := fs.String("checksum", "", "The expected checksum of \"verify file\", as type:value")
	args, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err
	}
	if done {
		return 0, nil
	}
	if fs.Changed("checksum") && (len(args) == 0 || args[0] != "file") {
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}
	var findings []checks.Finding
	switch {
	case len(args) == 2 && args[0] == "file":
		if *checksum == "" {
			return 1, errNoChecksum
		}
		if err = box.VerifyFile(ctx, args[1], *checksum); err != nil {
			return 1, err //nolint:wrapcheck // already a message for the user
		}
	case (len(args) == 1 || len(args) == 2) && args[0] == "box":
		findings, err = boxes(ctx, inv, args[1:])
	case len(args) == 1 && args[0] == "project":
		findings, err = project(inv)
	case len(args) == 1 && args[0] == "state":
		findings, err = machineState(inv)
	default:
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}
	if err != nil {
		return 1, err
	}
	return report(inv, findings)
}

func report(inv *cli.Invocation, findings []checks.Finding) (int, error) {
	failed := 0
	for _, f := range findings {
		if f.Failed {
			failed++
			inv.UI.Error("Problem: " + f.Message)
		} else {
			inv.UI.Warn("Warning: " + f.Message)
		}
	}
	if failed > 0 {
		return 1, ErrMismatch.With("count", failed)
	}
	inv.UI.Info("Verified: no problems found.")
	return 0, nil
}

// boxes checks the installed boxes, or those of one name.
func boxes(ctx context.Context, inv *cli.Invocation, names []string) ([]checks.Finding, error) {
	home, err := state.NewHome(inv.Platform)
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the directory
	}
	installed := box.New(box.Options{Home: home, Platform: inv.Platform})
	all, warnings, err := installed.List()
	if err != nil {
		return nil, err //nolint:wrapcheck // already a message for the user
	}
	var findings []checks.Finding
	for _, w := range warnings {
		findings = append(findings, checks.Finding{Failed: true, Message: w})
	}
	found := false
	for _, b := range all {
		if len(names) > 0 && b.Name != names[0] {
			continue
		}
		found = true
		problems, err := installed.Verify(ctx, b)
		if err != nil {
			return nil, err //nolint:wrapcheck // already a message for the user
		}
		for _, p := range problems {
			findings = append(findings, checks.Finding{
				Failed:  true,
				Message: fmt.Sprintf("box '%s' (v%s, %s): %s: %s", b.Name, b.Version, b.Provider, p.Path, p.Problem),
			})
		}
	}
	if len(names) > 0 && !found {
		return nil, box.ErrNotFound.With("name", names[0])
	}
	return findings, nil
}

// loadProject loads the configuration and registers its secrets, also when it
// fails.
func loadProject(inv *cli.Invocation) (*load.Result, error) {
	loaded, err := load.Load(inv.Platform, inv.PluginTypes)
	if loaded != nil {
		for _, value := range loaded.Sensitive {
			inv.Scrubber.Add(value)
		}
	}
	return loaded, err //nolint:wrapcheck // already a message for the user
}

func project(inv *cli.Invocation) ([]checks.Finding, error) {
	loaded, err := loadProject(inv)
	if err != nil {
		return nil, err
	}
	var findings []checks.Finding
	var names []string
	for _, d := range append(loaded.Warnings, loaded.Env.Validate()...) {
		findings = append(findings, checks.Finding{Failed: d.Severity == source.Error, Message: d.String()})
	}
	for _, m := range loaded.Env.Machines {
		names = append(names, m.Name)
	}
	dir, err := state.NewProject(inv.Platform, loaded.Root)
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the directory
	}
	layout, err := checks.Layout(dir, names)
	if err != nil {
		return nil, err //nolint:wrapcheck // already says what was read
	}
	return append(findings, layout...), nil
}

func machineState(inv *cli.Invocation) ([]checks.Finding, error) {
	home, err := state.NewHome(inv.Platform)
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the directory
	}
	findings, err := checks.Index(home)
	if err != nil {
		return nil, err //nolint:wrapcheck // already says what was read
	}

	loaded, err := loadProject(inv)
	switch {
	case errors.Is(err, load.ErrNoEnvironment):
		return findings, nil
	case err != nil:
		return append(findings, checks.Finding{
			Message: "the machines of this project were not checked because its configuration cannot be loaded; run \"vgo verify project\"",
		}), nil
	}
	dir, err := state.NewProject(inv.Platform, loaded.Root)
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the directory
	}
	indexed, err := checks.Indexed(home, dir)
	if err != nil {
		return nil, err //nolint:wrapcheck // already says what was read
	}
	return append(findings, indexed...), nil
}

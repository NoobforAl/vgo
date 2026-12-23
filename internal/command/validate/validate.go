// Package validate implements "vgo validate".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package validate

import (
	"context"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/config/source"
)

const usage = "Usage: vgo validate [options]\n\nValidates a Vagrantfile config"

// Command returns "vgo validate".
func Command() cli.Command {
	return cli.Command{
		Name:     "validate",
		Synopsis: "validates the Vagrantfile",
		Primary:  true,
		Run:      run,
	}
}

func run(_ context.Context, inv *cli.Invocation) (int, error) {
	fs := pflag.NewFlagSet("validate", pflag.ContinueOnError)
	ignoreProvider := fs.BoolP("ignore-provider", "p", false, "Ignores provider config options")
	args, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err
	}
	if done {
		return 0, nil
	}
	// Vagrant ignores extra arguments here; vgo does not ignore anything.
	if len(args) != 0 {
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}

	loaded, err := load.Load(inv.Platform, inv.PluginTypes)
	if err != nil {
		// Secrets named by a broken file must still not show in its errors.
		if loaded != nil {
			scrub(inv, loaded.Sensitive)
		}
		return 1, err
	}
	scrub(inv, loaded.Sensitive)

	loaded.Env.IgnoreProvider = *ignoreProvider
	var problems, warnings source.Diagnostics
	for _, d := range append(loaded.Warnings, loaded.Env.Validate()...) {
		if d.Severity == source.Error {
			problems = append(problems, d)
		} else {
			warnings = append(warnings, d)
		}
	}
	for _, d := range warnings {
		inv.UI.Warn("Warning: " + d.String())
	}
	if len(problems) > 0 {
		return 1, load.Invalid(problems) //nolint:wrapcheck // already a message for the user
	}
	inv.UI.Info("Vagrantfile validated successfully.")
	return 0, nil
}

func scrub(inv *cli.Invocation, values []string) {
	for _, value := range values {
		inv.Scrubber.Add(value)
	}
}

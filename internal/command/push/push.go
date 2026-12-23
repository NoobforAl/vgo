// Package push implements "vgo push".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package push

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/config/source"
	kit "github.com/NoobforAl/vgo/internal/push"
	"github.com/NoobforAl/vgo/internal/push/ftp"
	"github.com/NoobforAl/vgo/internal/push/heroku"
	"github.com/NoobforAl/vgo/internal/push/localexec"
)

const usage = "Usage: vgo push [options] [name]\n\n" +
	"Deploys the project as a push of the Vagrantfile says: \"name\" is the name\n" +
	"given to config.push.define, needed only if there are several."

// Errors about which push to run.
var (
	ErrNoPushes = apperr.New("push_none_defined",
		"The Vagrantfile does not define any 'push' strategies. In order to use\n"+
			"`vgo push`, you must define at least one push strategy:\n\n"+
			"    config.push.define \"ftp\" do |push|\n"+
			"      # ... push-specific options\n"+
			"    end").
		WithClass("Vagrant::Errors::PushesNotDefined")
	ErrNotDefined = apperr.New("push_not_defined",
		"The push strategy '%{name}' is not defined in the Vagrantfile. Defined\n"+
			"strategy names are:\n\n    %{pushes}").
		WithClass("Vagrant::Errors::PushStrategyNotDefined")
	ErrNameRequired = apperr.New("push_name_required",
		"The Vagrantfile defines more than one 'push' strategy. Please specify a\n"+
			"strategy. Defined strategy names are:\n\n    %{pushes}").
		WithClass("Vagrant::Errors::PushStrategyNotProvided")
	ErrAtlas = apperr.New("push_atlas_unsupported",
		"The push '%{name}' uses the atlas strategy, which vgo does not support:\n"+
			"HashiCorp shut the Atlas service down. Use the ftp, heroku or local-exec\n"+
			"strategy instead.")
)

// Command returns "vgo push". It is the only thing that runs a push.
func Command() cli.Command {
	return cli.Command{
		Name:     "push",
		Synopsis: "deploys code in this environment to a configured destination",
		Primary:  true,
		Run:      run,
	}
}

func run(ctx context.Context, inv *cli.Invocation) (int, error) {
	fs := pflag.NewFlagSet("push", pflag.ContinueOnError)
	args, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	if len(args) > 1 {
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}

	loaded, err := load.Load(inv.Platform, inv.PluginTypes)
	// Secrets named by a broken file must still not show in its errors.
	if loaded != nil {
		for _, value := range loaded.Sensitive {
			inv.Scrubber.Add(value)
		}
	}
	if err != nil || loaded == nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	for _, d := range loaded.Warnings {
		inv.UI.Warn("Warning: " + d.String())
	}

	name := ""
	if len(args) == 1 {
		name = args[0]
	}
	chosen, err := choose(loaded.Env.Pushes, name)
	if err != nil {
		return 1, err
	}
	if chosen.Strategy == config.PushAtlas {
		return 1, ErrAtlas.With("name", chosen.Name)
	}
	var problems source.Diagnostics
	for _, d := range chosen.Validate() {
		if d.Severity == source.Error {
			problems = append(problems, d)
		} else {
			inv.UI.Warn("Warning: " + d.String())
		}
	}
	if len(problems) > 0 {
		return 1, load.Invalid(problems) //nolint:wrapcheck // already a message for the user
	}

	env := kit.Env{
		Root: loaded.Root, UI: inv.UI, Runner: inv.Runner, Platform: inv.Platform, Stdin: inv.Stdin,
	}
	inv.Log.Debug("running a push", "name", chosen.Name, "strategy", chosen.Strategy)
	switch {
	case chosen.LocalExec != nil:
		status, runErr := localexec.Run(ctx, env, *chosen.LocalExec)
		return status, runErr //nolint:wrapcheck // already a message for the user
	case chosen.FTP != nil:
		err = ftp.Run(ctx, env, *chosen.FTP)
	case chosen.Heroku != nil:
		err = heroku.Run(ctx, env, *chosen.Heroku)
	default:
		err = fmt.Errorf("push %q: no code for the strategy %q", chosen.Name, chosen.Strategy)
	}
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	return 0, nil
}

// choose finds the push the command line means.
func choose(pushes []*config.Push, name string) (*config.Push, error) {
	names := make([]string, len(pushes))
	for i, p := range pushes {
		names[i] = p.Name
	}
	list := strings.Join(names, "\n    ")
	switch {
	case len(pushes) == 0:
		return nil, ErrNoPushes
	case name == "" && len(pushes) == 1:
		return pushes[0], nil
	case name == "":
		return nil, ErrNameRequired.With("pushes", list)
	}
	if i := slices.Index(names, name); i >= 0 {
		return pushes[i], nil
	}
	return nil, ErrNotDefined.With("name", name).With("pushes", list)
}

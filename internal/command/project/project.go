// Package project holds what the commands about machines share: opening the
// project of the working directory, flags, questions and SSH settings.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package project

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
)

// Running is the state ID that providers give a machine that is up.
const Running core.StateID = "running"

// NotCreatedMessage is said for a machine that a command has nothing to do with.
const NotCreatedMessage = "VM not created. Moving on..."

// ErrFlagUnsupported reports an option whose feature vgo does not have yet.
var ErrFlagUnsupported = apperr.New(apperr.CodeNotImplemented, "%{flag} is not implemented yet: %{reason}.")

var errNothingLoaded = errors.New("load the project: nothing was loaded")

// Project is the environment of one project: that of the working directory, or
// of a machine named by its ID.
type Project struct {
	*core.Environment
	Loaded *load.Result
	// Platform is the host as this project sees it.
	Platform platform.Platform
}

// Open loads the project around the working directory. It writes nothing.
func Open(inv *cli.Invocation, registry core.Registry) (*Project, error) {
	return openAt(inv, inv.Platform, registry)
}

func openAt(inv *cli.Invocation, host platform.Platform, registry core.Registry) (*Project, error) {
	loaded, err := load.Load(host, inv.PluginTypes)
	// Secrets named by a broken file must still not show in its errors.
	if loaded != nil {
		for _, value := range loaded.Sensitive {
			inv.Scrubber.Add(value)
		}
	}
	if err != nil || loaded == nil {
		if err == nil {
			err = errNothingLoaded
		}
		return nil, err //nolint:wrapcheck // already a message for the user
	}
	for _, d := range loaded.Warnings {
		inv.UI.Warn("Warning: " + d.String())
	}
	home, err := state.NewHome(host)
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the directory
	}
	stored, err := state.NewProject(host, loaded.Root)
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the directory
	}
	env, err := core.NewEnvironment(core.Options{
		Project: loaded, Home: home, State: stored, Registry: registry, UI: inv.UI,
		Platform: host, Interrupt: inv.Interrupt, Scrubber: inv.Scrubber, Logger: inv.Log, Runner: inv.Runner,
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // a programming error, already described
	}
	return &Project{Environment: env, Loaded: loaded, Platform: host}, nil
}

// Validate checks the configuration of the machines, each with the overrides of
// its provider.
func (p *Project) Validate(u ui.UI, machines []*core.Machine) error {
	var providers []string
	for _, m := range machines {
		providers = append(providers, m.ProviderName())
	}
	slices.Sort(providers)

	var problems source.Diagnostics
	for _, provider := range slices.Compact(providers) {
		env, err := p.Loaded.Resolve(provider)
		if err != nil {
			return err //nolint:wrapcheck // already a message for the user
		}
		for _, d := range env.Validate() {
			if !slices.ContainsFunc(machines, func(m *core.Machine) bool {
				return m.Name() == d.Machine && m.ProviderName() == provider
			}) {
				continue
			}
			if d.Severity == source.Error {
				problems = append(problems, d)
			} else {
				u.Warn("Warning: " + d.String())
			}
		}
	}
	if len(problems) > 0 {
		return load.Invalid(problems) //nolint:wrapcheck // already a message for the user
	}
	return nil
}

// Choice is a flag that also has a "--no-" form.
type Choice struct {
	Given bool // the command line named it
	Value bool
}

type choiceSide struct {
	choice *Choice
	negate bool
}

func (s choiceSide) String() string { return "false" }
func (s choiceSide) Type() string   { return "bool" }

func (s choiceSide) Set(text string) error {
	v, err := strconv.ParseBool(text)
	if err != nil {
		return fmt.Errorf("%q is not true or false: %w", text, err)
	}
	s.choice.Given, s.choice.Value = true, v != s.negate
	return nil
}

// Negatable adds "--name" and "--no-name", Vagrant's "--[no-]name".
func Negatable(fs *pflag.FlagSet, name string, def bool, usage string) *Choice {
	c := &Choice{Value: def}
	fs.Var(choiceSide{choice: c}, name, usage+" (--no-"+name+" turns it off)")
	fs.Var(choiceSide{choice: c, negate: true}, "no-"+name, "")
	for _, n := range []string{name, "no-" + name} {
		fs.Lookup(n).NoOptDefVal = "true"
	}
	fs.Lookup("no-" + name).Hidden = true
	return c
}

// Ask asks a question. A command that stops safely is not ended by Ctrl-C, so
// the wait for the answer watches the interrupt itself.
func Ask(ctx context.Context, interrupt <-chan struct{}, u ui.UI, question string) (string, error) {
	type reply struct {
		answer string
		err    error
	}
	answered := make(chan reply, 1)
	go func() {
		answer, err := u.Ask(question)
		answered <- reply{answer, err}
	}()
	select {
	case r := <-answered:
		if r.err != nil {
			return "", r.err
		}
		return strings.TrimSpace(r.answer), nil
	case <-interrupt:
		return "", action.ErrInterrupted
	case <-ctx.Done():
		return "", action.ErrInterrupted.Wrap(ctx.Err())
	}
}

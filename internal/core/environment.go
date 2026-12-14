// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
)

// Options is what an Environment is made of.
type Options struct {
	Project  *load.Result // required
	Home     *state.Home  // required
	State    *state.Project
	Registry Registry
	UI       ui.UI
	Platform platform.Platform
	// Interrupt is closed to ask running actions to stop at their next step
	// boundary. Cancelling the context of an action aborts it.
	Interrupt <-chan struct{}
	// Scrubber receives the secrets that provider overrides bring in.
	Scrubber *secrets.Scrubber
	Logger   *slog.Logger // nil discards
	// Runner runs the commands of this computer that triggers name. Nil runs
	// real programs.
	Runner process.Runner
}

// Environment is one project and its machines. It is safe for use by several
// goroutines.
type Environment struct {
	opts  Options
	hooks *action.Hooks

	mu       sync.Mutex
	machines map[machineKey]*Machine
	resolved map[string]*config.Environment // by provider
	usable   map[string]error
}

type machineKey struct{ name, provider string }

// NewEnvironment returns the environment of a loaded project. It reads and
// writes nothing.
func NewEnvironment(o Options) (*Environment, error) {
	if o.Project == nil || o.Project.Env == nil || o.Home == nil || o.State == nil ||
		o.Registry == nil || o.UI == nil || o.Platform.LookupEnv == nil {
		return nil, errors.New("create an environment: the project, home, project state, registry, UI and platform are required")
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return &Environment{
		opts:     o,
		hooks:    o.Registry.Hooks(),
		machines: map[machineKey]*Machine{},
		resolved: map[string]*config.Environment{},
		usable:   map[string]error{},
	}, nil
}

// MachineNames returns the configured machines in the order defined.
func (e *Environment) MachineNames() []string {
	names := make([]string, 0, len(e.opts.Project.Env.Machines))
	for _, m := range e.opts.Project.Env.Machines {
		names = append(names, m.Name)
	}
	return names
}

// PrimaryName returns the primary machine, if the project has one.
func (e *Environment) PrimaryName() (string, bool) {
	for _, m := range e.opts.Project.Env.Machines {
		if m.Primary {
			return m.Name, true
		}
	}
	return "", false
}

func (e *Environment) configured(name string) (*config.Machine, error) {
	for _, m := range e.opts.Project.Env.Machines {
		if m.Name == name {
			return m, nil
		}
	}
	return nil, ErrMachineNotFound.With("name", name)
}

// activeProviders returns the providers under which the machine exists.
func (e *Environment) activeProviders(name string) ([]string, error) {
	refs, err := e.opts.State.Machines()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range refs {
		if r.Name == name {
			out = append(out, r.Provider)
		}
	}
	return out, nil
}

// Machine returns the named machine. A machine that exists keeps its provider,
// and requesting another one is an error. Otherwise the requested provider is
// used, or the default one if it is empty. It writes nothing, except to the
// global index when the project has moved.
func (e *Environment) Machine(ctx context.Context, name, provider string) (*Machine, error) {
	if _, err := e.configured(name); err != nil {
		return nil, err
	}
	active, err := e.activeProviders(name)
	if err != nil {
		return nil, err
	}
	switch {
	case len(active) == 0:
		if provider == "" {
			if provider, err = e.DefaultProvider(ctx, name); err != nil {
				return nil, err
			}
		}
	case provider == "":
		provider = active[0]
	case !slices.Contains(active, provider):
		return nil, ErrActiveDifferentProvider.With("name", name).
			With("active_provider", active[0]).With("requested_provider", provider)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	key := machineKey{name, provider}
	if m, ok := e.machines[key]; ok {
		return m, nil
	}
	m, err := e.newMachine(ctx, name, provider)
	if err != nil {
		return nil, err
	}
	e.machines[key] = m
	return m, nil
}

// newMachine builds a machine. The caller holds e.mu.
func (e *Environment) newMachine(ctx context.Context, name, provider string) (*Machine, error) {
	desc, ok := e.opts.Registry.Provider(provider)
	if !ok {
		return nil, e.notFound(name, provider)
	}
	if err := e.checkUsable(ctx, desc); err != nil {
		if ctx.Err() != nil {
			return nil, action.ErrInterrupted.Wrap(ctx.Err())
		}
		return nil, ErrProviderNotUsable.With("machine", name).With("provider", provider).
			With("message", err.Error())
	}

	cfg, err := e.config(name, provider)
	if err != nil {
		return nil, err
	}
	data, err := e.opts.State.Machine(name, provider)
	if err != nil {
		return nil, err
	}
	m := &Machine{
		env:    e,
		name:   name,
		desc:   desc,
		config: cfg,
		data:   data,
		ui:     e.opts.UI.Prefixed(name),
	}
	if m.id, m.indexID, err = m.readIDs(); err != nil {
		return nil, err
	}
	if m.impl, err = desc.New(m); err != nil {
		return nil, fmt.Errorf("set up the provider %q of machine %q: %w", provider, name, err)
	}
	if m.impl == nil {
		return nil, fmt.Errorf("set up the provider %q of machine %q: it returned nothing", provider, name)
	}
	if err = e.noteMoved(ctx, m); err != nil {
		return nil, fmt.Errorf("update the machine index for %q: %w", name, err)
	}
	m.ui.Machine("metadata", "provider", provider)
	return m, nil
}

const movedWarning = "This machine used to live in %s but it's now at %s.\n" +
	"Depending on your current provider you may need to change the name of\n" +
	"the machine to run it as a different machine."

// noteMoved warns when a machine was last used from another directory, as
// Vagrant does, and points the global index here, so that the ID of the machine
// keeps working.
func (e *Environment) noteMoved(ctx context.Context, m *Machine) error {
	if m.indexID == "" {
		return nil
	}
	moved := func() (state.Entry, bool, error) {
		entry, ok, err := e.opts.Home.Index().Get(m.indexID)
		return entry, ok && !sameDir(entry.ProjectDir, m.ProjectDir()), err
	}
	// The lock is taken only when there is something to write.
	if _, changed, err := moved(); err != nil || !changed {
		return err
	}
	return m.exclusive(ctx, func() error {
		entry, changed, err := moved()
		if err != nil || !changed {
			return err
		}
		m.ui.Warn(fmt.Sprintf(movedWarning, entry.ProjectDir, m.ProjectDir()))
		entry.ProjectDir, entry.DotfileDir = m.ProjectDir(), e.opts.State.Dir()
		entry.VagrantfileName = e.projectFileName()
		_, err = e.opts.Home.Index().Set(ctx, entry)
		return err
	})
}

// sameDir says whether two paths name one directory, however they are spelled.
func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(x, y)
}

// reloadConfig resolves the files of the project again for one provider.
func (e *Environment) reloadConfig(name, provider string) (*config.Config, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.resolved, provider)
	return e.config(name, provider)
}

// config returns the configuration of a machine with the overrides of its
// provider. The caller holds e.mu.
func (e *Environment) config(name, provider string) (*config.Config, error) {
	env, ok := e.resolved[provider]
	if !ok {
		var err error
		env, err = e.opts.Project.Resolve(provider)
		// Also when it failed: the message may quote one of them.
		e.scrub(env)
		if err != nil {
			return nil, err
		}
		e.resolved[provider] = env
	}
	for _, m := range env.Machines {
		if m.Name == name {
			return m.Config, nil
		}
	}
	return nil, ErrMachineNotFound.With("name", name)
}

func (e *Environment) scrub(env *config.Environment) {
	if env == nil || e.opts.Scrubber == nil {
		return
	}
	for _, secret := range env.Sensitive() {
		e.opts.Scrubber.Add(secret)
	}
}

func (e *Environment) notFound(machine, provider string) error {
	var names []string
	for _, d := range e.opts.Registry.Providers() {
		names = append(names, d.Name)
	}
	list := strings.Join(names, ", ")
	if list == "" {
		list = "N/A"
	}
	err := ErrProviderNotFound
	if lower := strings.ToLower(provider); slices.Contains(names, lower) {
		err = ErrProviderNotFoundSuggestion.With("suggestion", lower)
	}
	return err.With("machine", machine).With("provider", provider).With("providers", list)
}

// checkUsable asks a provider once whether it works here. The caller holds e.mu.
func (e *Environment) checkUsable(ctx context.Context, d ProviderDescriptor) error {
	if err, ok := e.usable[d.Name]; ok {
		return err
	}
	err := d.Usable(ctx)
	// An answer cut short says nothing about the provider.
	if ctx.Err() == nil {
		e.usable[d.Name] = err
	}
	return err
}

func (e *Environment) projectFileName() string {
	return filepath.Base(e.opts.Project.ProjectFile)
}

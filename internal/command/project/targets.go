// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package project

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
)

// Errors about an entry of the global index that no longer leads to its machine.
var (
	ErrProjectFileGone = apperr.New("machine_index_no_project_file",
		"The machine %{id} belongs to the project in this directory, which has\n"+
			"no %{file} any more:\n\n%{dir}")
	ErrStaleEntry = apperr.New("machine_index_stale",
		"The global index is out of date: the machine %{id} was\n"+
			"in %{dir}, which now holds the machine %{other}.\n"+
			"The entry was removed. Run `vgo global-status` to see the machines.")
)

// defaultFiles are the project files looked for without VAGRANT_VAGRANTFILE.
var defaultFiles = []string{"Vagrantfile.hcl", "Vagrantfile", "vagrantfile"}

// The shortest and longest text that can name a machine of the global index.
const (
	minIDLength = 7
	maxIDLength = 32
)

// Selection is the machines a command is about. Machines named by their ID in
// the global index can belong to several projects.
type Selection struct {
	Machines []*core.Machine
	from     map[*core.Machine]*Project
}

// Finder turns the names of a command line into machines. It opens the project
// of the working directory only when something needs it, and only once.
type Finder struct {
	inv      *cli.Invocation
	registry core.Registry

	tried    bool
	local    *Project
	localErr error
	// indexed holds the projects opened for IDs: several can share one.
	indexed map[[3]string]*Project
}

// NewFinder returns a Finder for one run of a command.
func NewFinder(inv *cli.Invocation, registry core.Registry) *Finder {
	return &Finder{inv: inv, registry: registry, indexed: map[[3]string]*Project{}}
}

// Select is Finder.Select for a command that needs nothing else of the Finder.
func Select(ctx context.Context, inv *cli.Invocation, registry core.Registry,
	names []string, o core.TargetOptions,
) (*Selection, error) {
	return NewFinder(inv, registry).Select(ctx, names, o)
}

// Local returns the project of the working directory.
func (f *Finder) Local() (*Project, error) {
	if !f.tried {
		f.tried = true
		f.local, f.localErr = Open(f.inv, f.registry)
	}
	return f.local, f.localErr
}

// Select returns the machines of the names, as core.Environment.Targets does. A
// name can also be the ID of a machine in the global index, or the start of one,
// and then works from any directory. As in Vagrant, the index is asked first.
func (f *Finder) Select(ctx context.Context, names []string, o core.TargetOptions) (*Selection, error) {
	s := &Selection{from: map[*core.Machine]*Project{}}
	if len(names) == 0 {
		return s, f.addLocal(ctx, s, nil, o)
	}

	entries := make([]*state.Entry, len(names))
	needsProject := false
	for i, name := range names {
		entry, err := f.lookup(name)
		if err != nil {
			return nil, err
		}
		entries[i] = entry
		needsProject = needsProject || entry == nil
	}
	// Without the project no other name can be right: say so before any work.
	if needsProject {
		if _, err := f.Local(); err != nil {
			return nil, err
		}
	}

	// Which machine a command for one means is decided over all the names.
	single, reverse := o.Single, o.Reverse
	o.Single, o.Reverse = false, false
	for i, name := range names {
		var err error
		if entries[i] != nil {
			err = f.addIndexed(ctx, s, *entries[i], o.Provider)
		} else {
			err = f.addLocal(ctx, s, []string{name}, o)
		}
		if err != nil {
			return nil, err
		}
	}
	if single && len(s.Machines) != 1 {
		return f.primary(ctx, o.Provider)
	}
	if reverse {
		slices.Reverse(s.Machines)
	}
	return s, nil
}

// lookup returns the entry of the global index that name stands for, or nil.
func (f *Finder) lookup(name string) (*state.Entry, error) {
	// Only what can be an ID reads the index: names of machines are the rule.
	if len(name) < minIDLength || len(name) > maxIDLength || strings.Trim(name, "0123456789abcdef") != "" {
		return nil, nil
	}
	home, err := state.NewHome(f.inv.Platform)
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the directory
	}
	entry, ok, err := home.Index().Get(name)
	if err != nil || !ok {
		return nil, err //nolint:wrapcheck // already a message for the user
	}
	return &entry, nil
}

func (f *Finder) addLocal(ctx context.Context, s *Selection, names []string, o core.TargetOptions) error {
	p, err := f.Local()
	if err != nil {
		return err
	}
	machines, err := p.Targets(ctx, names, o)
	if err != nil {
		return err //nolint:wrapcheck // already a message for the user
	}
	for _, m := range machines {
		s.add(p, m)
	}
	return nil
}

// primary is the choice of a command for one machine that was given several.
func (f *Finder) primary(ctx context.Context, provider string) (*Selection, error) {
	p, err := f.Local()
	if errors.Is(err, load.ErrNoEnvironment) {
		return nil, core.ErrMultiVMTargetRequired
	}
	if err != nil {
		return nil, err
	}
	name, ok := p.PrimaryName()
	if !ok {
		return nil, core.ErrMultiVMTargetRequired
	}
	s := &Selection{from: map[*core.Machine]*Project{}}
	return s, f.addLocal(ctx, s, []string{name}, core.TargetOptions{Provider: provider})
}

// addIndexed adds the machine of an entry of the global index, from its own
// project. An entry that leads nowhere is removed, as Vagrant does.
func (f *Finder) addIndexed(ctx context.Context, s *Selection, e state.Entry, provider string) error {
	if provider != "" && provider != e.Provider {
		return core.ErrActiveDifferentProvider.With("name", e.Name).
			With("active_provider", e.Provider).With("requested_provider", provider)
	}
	key := [3]string{e.ProjectDir, e.DotfileDir, e.VagrantfileName}
	p, ok := f.indexed[key]
	if !ok {
		var err error
		p, err = OpenEntry(f.inv, f.registry, e)
		if errors.Is(err, load.ErrNoWorkingDirectory) {
			return errors.Join(err, f.drop(ctx, e.ID))
		}
		if err != nil {
			return err
		}
		f.indexed[key] = p
	}
	m, err := p.Machine(ctx, e.Name, e.Provider)
	if err != nil {
		return err //nolint:wrapcheck // already a message for the user
	}
	// Another machine of the same name has taken its place. Acting on it, say
	// with "destroy", is not what the ID asked for.
	if other := m.IndexID(); other != "" && other != e.ID {
		stale := ErrStaleEntry.With("id", short(e.ID)).With("dir", e.ProjectDir).With("other", short(other))
		return errors.Join(stale, f.drop(ctx, e.ID))
	}
	s.add(p, m)
	return nil
}

func (f *Finder) drop(ctx context.Context, id string) error {
	home, err := state.NewHome(f.inv.Platform)
	if err != nil {
		return err //nolint:wrapcheck // already names the directory
	}
	if err := home.Index().Delete(ctx, id); err != nil {
		return fmt.Errorf("remove the machine %s from the global index: %w", short(id), err)
	}
	return nil
}

// short is an index ID as "global-status" shows it.
func short(id string) string { return id[:min(len(id), minIDLength)] }

// add adds a machine unless it is there already: two names can stand for one.
func (s *Selection) add(p *Project, m *core.Machine) {
	dir := filepath.Clean(m.Data().Dir())
	if slices.ContainsFunc(s.Machines, func(other *core.Machine) bool {
		have := filepath.Clean(other.Data().Dir())
		return have == dir || (p.Platform.OS == "windows" && strings.EqualFold(have, dir))
	}) {
		return
	}
	s.Machines = append(s.Machines, m)
	s.from[m] = p
}

// Platform is the host as the project of the machine sees it: a machine found by
// its ID keeps the state directory it was created with.
func (s *Selection) Platform(m *core.Machine) platform.Platform {
	if p := s.from[m]; p != nil {
		return p.Platform
	}
	return platform.Host() // not a machine of the selection
}

// Validate is Project.Validate for the machines of every project.
func (s *Selection) Validate(u ui.UI) error {
	var order []*Project
	machines := map[*Project][]*core.Machine{}
	for _, m := range s.Machines {
		p := s.from[m]
		if _, ok := machines[p]; !ok {
			order = append(order, p)
		}
		machines[p] = append(machines[p], m)
	}
	for _, p := range order {
		if err := p.Validate(u, machines[p]); err != nil {
			return err
		}
	}
	return nil
}

// RunBatch is core.Environment.RunBatch for the machines of the selection.
func (s *Selection) RunBatch(ctx context.Context, allowParallel bool,
	do func(ctx context.Context, m *core.Machine) error,
) error {
	if len(s.Machines) == 0 {
		return nil
	}
	// The batch needs only what every project of one run has in common.
	first := s.from[s.Machines[0]]
	if first == nil {
		return errNothingLoaded
	}
	return first.RunBatch(ctx, s.Machines, allowParallel, do) //nolint:wrapcheck // already a message for the user
}

// Vanished reports that dir is not a directory any more. Any other failure to
// look is an error: it does not say that the project is gone.
func Vanished(dir string) (bool, error) {
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("look for the project directory: %w", err)
	}
	return !info.IsDir(), nil
}

// EntryPlatform is the host as seen from the project of an index entry: its
// directory, its file and its state directory, whatever the environment says
// about the working directory.
func EntryPlatform(p platform.Platform, e state.Entry) platform.Platform {
	lookup, dir := p.LookupEnv, e.ProjectDir
	p.Getwd = func() (string, error) { return dir, nil }
	p.LookupEnv = func(key string) (string, bool) {
		switch key {
		case "VAGRANT_CWD":
			return "", false
		case "VAGRANT_VAGRANTFILE":
			if e.VagrantfileName == "" || slices.Contains(defaultFiles, e.VagrantfileName) {
				return "", false
			}
			return e.VagrantfileName, true
		case "VGO_DOTFILE_PATH":
			if e.DotfileDir != "" {
				return e.DotfileDir, true
			}
		}
		return lookup(key)
	}
	return p
}

// OpenEntry loads the project of an index entry. A directory that is gone gives
// load.ErrNoWorkingDirectory.
func OpenEntry(inv *cli.Invocation, registry core.Registry, e state.Entry) (*Project, error) {
	gone, err := Vanished(e.ProjectDir)
	if err != nil {
		return nil, err
	}
	if gone {
		return nil, load.ErrNoWorkingDirectory.With("cwd", e.ProjectDir)
	}
	// The loader would go on to the parent directories and find another project.
	files := defaultFiles
	if e.VagrantfileName != "" && !slices.Contains(defaultFiles, e.VagrantfileName) {
		files = []string{e.VagrantfileName}
	}
	if !slices.ContainsFunc(files, func(name string) bool {
		info, err := os.Stat(filepath.Join(e.ProjectDir, name))
		return err == nil && info.Mode().IsRegular()
	}) {
		return nil, ErrProjectFileGone.With("id", short(e.ID)).
			With("file", strings.Join(files, " or ")).With("dir", e.ProjectDir)
	}
	return openAt(inv, EntryPlatform(inv.Platform, e), registry)
}

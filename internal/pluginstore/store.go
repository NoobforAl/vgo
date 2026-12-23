// Package pluginstore keeps the installed plugins, in the "plugins" directory of
// the vgo home. Each plugin has a directory of its own with its program and a
// record, vgo-plugin.json, that vgo writes from what the plugin says about
// itself.
//
// A plugin is a program of the user's choice and runs with the user's rights.
package pluginstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/state"
)

// RecordName is the file that says what an installed plugin provides.
const RecordName = "vgo-plugin.json"

const (
	dirName  = "plugins"
	lockName = "plugins"
	// Names that start with a dot are no plugin names, so what is built or
	// removed can live next to the plugins.
	stagingPattern = ".staging-*"
	removedPrefix  = ".removed-"
	// maxRecord bounds what is read of a record.
	maxRecord = 1 << 20
)

// Errors to compare with errors.Is.
var (
	ErrInstall = apperr.New("plugin_install_failed",
		"The plugin could not be installed from %{source}: %{reason}.")
	ErrConflict = apperr.New("plugin_conflict",
		"The plugin '%{name}' cannot be installed: %{reason}.")
	ErrNoGo = apperr.New("plugin_go_missing",
		"Go was not found, and it is needed to build a plugin from its source.\n"+
			"Install Go (https://go.dev/dl/), or give the path of a built program.")
	ErrBuild = apperr.New("plugin_build_failed",
		"The plugin in %{source} could not be built:\n\n%{output}")
	ErrNotInstalled = apperr.New("plugin_not_installed",
		"The plugin '%{name}' is not currently installed.").
		WithClass("Vagrant::Errors::PluginNotInstalled")
	ErrNoType = apperr.New("plugin_type_missing",
		"No installed plugin provides the %{kind} '%{type}'.")
)

// Plugin is an installed plugin, as its record describes it.
type Plugin struct {
	pluginproto.Description
	// Program is the file name of the program in the directory of the plugin.
	Program string `json:"program"`

	dir string
}

// Path returns where the program is.
func (p Plugin) Path() string { return filepath.Join(p.dir, p.Program) }

// Options is what a Store works with.
type Options struct {
	// Platform chooses the vgo home.
	Platform platform.Platform
	// Runner runs "go build".
	Runner process.Runner
}

// Store is the installed plugins of one vgo home. It is safe for use by several
// goroutines, and several vgo processes may use one home.
type Store struct{ o Options }

// New returns a Store. It reads and writes nothing.
func New(o Options) *Store { return &Store{o} }

// home returns the vgo home, after checking that it may be read.
func (s *Store) home() (*state.Home, error) {
	home, err := state.NewHome(s.o.Platform)
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the directory
	}
	if err := home.Check(); err != nil {
		return nil, err //nolint:wrapcheck // already a message for the user
	}
	return home, nil
}

// List returns the installed plugins in the order of their names. It starts no
// plugin and writes nothing. A directory that does not hold a usable plugin is
// left out and reported in warnings.
func (s *Store) List() (plugins []Plugin, warnings []string, err error) {
	home, err := s.home()
	if err != nil {
		return nil, nil, err
	}
	dir := filepath.Join(home.Dir(), dirName)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("list the plugins: %w", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || !e.IsDir() {
			continue
		}
		p, err := load(filepath.Join(dir, e.Name()), e.Name())
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("The plugin in %s is ignored: %v.\n"+
				"Install it again, or delete that directory.", filepath.Join(dir, e.Name()), err))
			continue
		}
		plugins = append(plugins, p)
	}
	return plugins, warnings, nil
}

// load reads and checks the record in dir, which must be that of the plugin name.
func load(dir, name string) (Plugin, error) {
	var p Plugin
	f, err := os.Open(filepath.Join(dir, RecordName))
	if err != nil {
		return p, fmt.Errorf("its record cannot be read: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxRecord+1))
	if err = errors.Join(readErr, f.Close()); err != nil {
		return p, fmt.Errorf("its record cannot be read: %w", err)
	}
	if len(data) > maxRecord {
		return p, errors.New("its record is too large")
	}
	if err = json.Unmarshal(data, &p); err != nil {
		return p, fmt.Errorf("its record is not valid: %w", err)
	}
	p.dir = dir
	switch {
	case !pluginproto.Supported(p.Protocol):
		return p, fmt.Errorf("it speaks protocol %d and this vgo speaks %s", p.Protocol, pluginproto.Spoken)
	case p.Name != name:
		return p, fmt.Errorf("its record is of the plugin %q", p.Name)
	case !plainFile(p.Program):
		return p, fmt.Errorf("its record names %q, which is not a file of its directory", p.Program)
	}
	if err = valid(p.Description); err != nil {
		return p, err
	}
	info, err := os.Lstat(p.Path())
	if err != nil {
		return p, fmt.Errorf("its program cannot be found: %w", err)
	}
	if !info.Mode().IsRegular() {
		return p, fmt.Errorf("its program %q is not a file", p.Program)
	}
	return p, nil
}

// plainFile reports whether name is the name of a file, with no directory.
func plainFile(name string) bool {
	return filepath.IsLocal(name) && name != "." && !strings.ContainsAny(name, "/\\\x00")
}

// validName is pluginproto.ValidName, without the names a system keeps for
// devices: such a name cannot be a directory.
func validName(name string) bool {
	return pluginproto.ValidName(name) && filepath.IsLocal(name)
}

// valid checks the names a plugin gives.
func valid(d pluginproto.Description) error {
	if !validName(d.Name) {
		return fmt.Errorf("the plugin name %q is not allowed", d.Name)
	}
	seen := map[string]bool{}
	for _, t := range provided(d) {
		if !pluginproto.ValidName(t.name) {
			return fmt.Errorf("the %s name %q is not allowed", t.kind, t.name)
		}
		if seen[string(t.kind)+" "+t.name] {
			return fmt.Errorf("the %s %q is there twice", t.kind, t.name)
		}
		seen[string(t.kind)+" "+t.name] = true
	}
	for _, p := range d.Providers {
		// The data of a machine is kept in a directory of this name.
		if !validName(p.Type) {
			return fmt.Errorf("the provider name %q is not allowed", p.Type)
		}
		for _, format := range p.BoxFormats {
			if !validName(format) {
				return fmt.Errorf("the box format %q is not allowed", format)
			}
		}
	}
	return nil
}

// thing is one command or type of a plugin.
type thing struct {
	kind Kind
	name string
}

func provided(d pluginproto.Description) []thing {
	var out []thing
	for _, c := range d.Commands {
		out = append(out, thing{Command, c.Name})
	}
	for _, t := range d.Provisioners {
		out = append(out, thing{Provisioner, t})
	}
	for _, t := range d.SyncedFolders {
		out = append(out, thing{SyncedFolder, t})
	}
	for _, p := range d.Providers {
		out = append(out, thing{Provider, p.Type})
	}
	return out
}

// conflict says why the plugin cannot be installed next to vgo and the others.
// An installed plugin of the same name is to be replaced and does not count.
func conflict(d pluginproto.Description, others []Plugin) error {
	for _, t := range provided(d) {
		fail := func(reason string) error {
			return ErrConflict.With("name", d.Name).With("reason", reason)
		}
		if Builtin(t.kind, t.name) {
			if t.kind == Provider {
				// vgo may not have it yet.
				return fail(fmt.Sprintf("vgo keeps the provider name %q for itself", t.name))
			}
			return fail(fmt.Sprintf("vgo already has the %s %q, and a plugin cannot replace it", t.kind, t.name))
		}
		for _, o := range others {
			if o.Name != d.Name && slices.Contains(provided(o.Description), t) {
				return fail(fmt.Sprintf("the plugin %q already provides the %s %q", o.Name, t.kind, t.name))
			}
		}
	}
	return nil
}

// Another process, such as a virus scanner looking at a program that was just
// built or run, can make Windows refuse a rename or a delete for a moment.
const retryFor = 3 * time.Second

func retry(op func() error) error {
	deadline := time.Now().Add(retryFor)
	for wait := time.Millisecond; ; wait = min(2*wait, 100*time.Millisecond) {
		err := op()
		if err == nil || errors.Is(err, fs.ErrNotExist) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(wait)
	}
}

func rename(from, to string) error {
	return retry(func() error { return os.Rename(from, to) }) //nolint:wrapcheck // the callers add what failed
}

func removeAll(path string) error {
	return retry(func() error { return os.RemoveAll(path) }) //nolint:wrapcheck // the callers add what failed
}

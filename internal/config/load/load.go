// Package load finds the configuration files of the current project, reads them
// and resolves them into machines. It only reads.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package load

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/hclfile"
	"github.com/NoobforAl/vgo/internal/config/rubyfile"
	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/state"
)

// CompatVersion is the Vagrant version that "require_version" is checked against
// (ADR-015).
const CompatVersion = "2.4.10"

// DefaultProvider is the provider whose overrides Result.Env has when
// VAGRANT_DEFAULT_PROVIDER is unset. A machine's own provider is applied by
// Result.Resolve.
const DefaultProvider = "virtualbox"

// maxFileSize bounds how much of one configuration file is read.
const maxFileSize = 1 << 20

// Errors this package raises.
var (
	ErrNoEnvironment = apperr.New("no_environment",
		"A Vagrant environment is required to run this command. No %{names} was\n"+
			"found in %{cwd} or any directory above it.").
		WithClass("Vagrant::Errors::NoEnvironmentError")
	ErrNoWorkingDirectory = apperr.New("environment_non_existent_cwd",
		"The working directory for vgo doesn't exist! This is the specified working\n"+
			"directory:\n\n%{cwd}").
		WithClass("Vagrant::Errors::EnvironmentNonExistentCWD")
	ErrInvalidConfig = apperr.New("config_invalid",
		"There are errors in the configuration. Please fix them and try again:\n\n%{errors}").
		WithClass("Vagrant::Errors::ConfigInvalid")
)

// Result is a loaded project.
type Result struct {
	// Root is the directory holding the project file.
	Root string
	// ProjectFile is the file that was read from Root.
	ProjectFile string
	Env         *config.Environment
	// Warnings holds everything that did not stop loading.
	Warnings source.Diagnostics
	// Sensitive holds the values to scrub from all output.
	Sensitive []string

	layers  []config.Layer
	options config.Options
}

// Resolve resolves the files Load read once more, with the override blocks of
// provider, or with none if it is empty. It reads no file but the Vagrantfiles of
// installed boxes. With
// ErrInvalidConfig the environment may be non-nil: only its sensitive values are
// usable.
func (r *Result) Resolve(provider string) (*config.Environment, error) {
	if len(r.layers) == 0 {
		return nil, errors.New("resolve the configuration: no project was loaded")
	}
	opts := r.options
	opts.Provider = provider
	env, err := config.Resolve(r.layers, opts)
	if err != nil {
		return env, invalid(err)
	}
	return env, nil
}

// Load reads the project around the working directory. The error is
// ErrNoEnvironment when there is no project file, and ErrInvalidConfig, wrapping
// source.Diagnostics, when a file cannot be used. With ErrInvalidConfig the
// result may be non-nil, holding only Sensitive: scrub those before showing the
// error. plugins are the types of the installed plugins, which the files may
// name; the zero value accepts none.
func Load(p platform.Platform, plugins config.PluginTypes) (*Result, error) {
	cwd, err := workingDirectory(p)
	if err != nil {
		return nil, err
	}
	names := fileNames(p)
	root, found, err := findRoot(cwd, names)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, ErrNoEnvironment.With("names", strings.Join(names, " or ")).With("cwd", cwd)
	}

	res := &Result{Root: root, ProjectFile: filepath.Join(root, found[0])}
	if len(found) > 1 && isHCL(found[0]) {
		res.Warnings = append(res.Warnings, source.Diagnostic{
			Severity: source.Warning,
			Pos:      source.Pos{File: res.ProjectFile},
			Message:  fmt.Sprintf("using %s and ignoring %s in the same directory", found[0], found[1]),
		})
	}

	layers, err := readLayers(p, res.ProjectFile, names, plugins.ProviderNames())
	if err != nil {
		return nil, invalid(err)
	}

	provider := p.Getenv("VAGRANT_DEFAULT_PROVIDER")
	if provider == "" {
		provider = DefaultProvider
	}
	res.layers = layers
	boxes, warnings, err := boxLayer(p, plugins)
	if err != nil {
		return nil, err
	}
	res.Warnings = append(res.Warnings, warnings...)
	res.options = config.Options{
		LookupEnv: p.LookupEnv, Root: root, VagrantVersion: CompatVersion, BoxLayer: boxes, PluginTypes: plugins,
	}
	env, err := res.Resolve(provider)
	if env != nil {
		res.Sensitive = env.Sensitive()
	}
	if err != nil {
		return &Result{Sensitive: res.Sensitive}, err
	}
	res.Env = env
	res.Warnings = append(res.Warnings, env.Warnings...)
	return res, nil
}

// invalid wraps configuration diagnostics in ErrInvalidConfig and passes other
// errors on.
func invalid(err error) error {
	if diags, ok := errors.AsType[source.Diagnostics](err); ok {
		return Invalid(diags)
	}
	return err
}

// Invalid returns ErrInvalidConfig for the diagnostics.
func Invalid(diags source.Diagnostics) error {
	err := ErrInvalidConfig.With("errors", diags.Error())
	err.NotImplemented = diags.NotImplemented()
	return err
}

func workingDirectory(p platform.Platform) (string, error) {
	wd, err := p.Getwd()
	if err != nil {
		return "", fmt.Errorf("find the working directory: %w", err)
	}
	cwd := p.Getenv("VAGRANT_CWD")
	if cwd == "" {
		return wd, nil
	}
	if !filepath.IsAbs(cwd) {
		cwd = filepath.Join(wd, cwd)
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return "", ErrNoWorkingDirectory.With("cwd", cwd)
	}
	return filepath.Clean(cwd), nil
}

// fileNames lists the project file names, the preferred one first.
func fileNames(p platform.Platform) []string {
	if name := p.Getenv("VAGRANT_VAGRANTFILE"); name != "" {
		return []string{name}
	}
	return []string{"Vagrantfile.hcl", "Vagrantfile", "vagrantfile"}
}

// findRoot walks up from dir to the first directory holding one of names and
// returns the ones present there, in order of preference.
func findRoot(dir string, names []string) (root string, found []string, err error) {
	for {
		found, err = present(dir, names)
		if err != nil || len(found) > 0 {
			return dir, found, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil, nil
		}
		dir = parent
	}
}

// present returns the names that are regular files in dir. A file system that
// ignores case reports "Vagrantfile" and "vagrantfile" as one file, which is
// listed once.
func present(dir string, names []string) ([]string, error) {
	var out []string
	var seen []os.FileInfo
	for _, name := range names {
		info, err := os.Stat(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("look for %s: %w", name, err)
		}
		if !info.Mode().IsRegular() || contains(seen, info) {
			continue
		}
		seen = append(seen, info)
		out = append(out, name)
	}
	return out, nil
}

func contains(seen []os.FileInfo, info os.FileInfo) bool {
	for _, s := range seen {
		if os.SameFile(s, info) {
			return true
		}
	}
	return false
}

// readLayers returns the home layer, if any, then the project layer.
func readLayers(p platform.Platform, project string, names, plugins []string) ([]config.Layer, error) {
	var layers []config.Layer

	home, _, err := state.HomeDir(p)
	if err != nil {
		return nil, fmt.Errorf("find the home directory: %w", err)
	}
	found, err := present(home, names)
	if err != nil {
		return nil, err
	}
	paths := map[string]string{"project": project}
	if len(found) > 0 {
		path := filepath.Join(home, found[0])
		if !samePath(path, project) {
			paths["home"] = path
		}
	}

	for _, name := range []string{"home", "project"} {
		path, ok := paths[name]
		if !ok {
			continue
		}
		file, err := readFile(path, plugins)
		if err != nil {
			return nil, err
		}
		layers = append(layers, config.Layer{Name: name, File: file})
	}
	return layers, nil
}

// boxLayer returns how to read the Vagrantfile inside an installed box, the
// lowest layer of a machine that uses it. It only reads. A home directory that
// vgo may not use holds no box of vgo's, so there is then no box layer, and a
// warning says why.
func boxLayer(p platform.Platform, plugins config.PluginTypes) (func(name, version, architecture, provider string) (*source.File, error), source.Diagnostics, error) {
	home, err := state.NewHome(p)
	if err != nil {
		return nil, nil, fmt.Errorf("find the home directory: %w", err)
	}
	if err := home.Check(); err != nil {
		return nil, source.Diagnostics{{
			Severity: source.Warning,
			Pos:      source.Pos{File: home.Dir()},
			Message:  "the Vagrantfiles inside boxes are not read: " + err.Error(),
		}}, nil
	}
	store := box.New(box.Options{Home: home, Platform: p})
	return func(name, version, architecture, provider string) (*source.File, error) {
		query := box.Query{Name: name, Version: version, Architecture: architecture}
		if provider != "" {
			query.Providers = plugins.BoxFormats(provider)
		}
		found, ok, err := store.Find(query)
		if err != nil || !ok {
			return nil, err //nolint:wrapcheck // the decoder names the box
		}
		path := filepath.Join(found.Dir, "Vagrantfile")
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		// A box may name the key it carries, which no other file may. It does
		// not learn of plugins: it may not configure their providers.
		return readWith(path, rubyfile.ParseBox, nil)
	}, nil, nil
}

func samePath(a, b string) bool {
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(x, y)
}

// readFile parses one file and the files it includes. plugins are the providers
// of plugins.
func readFile(path string, plugins []string) (*source.File, error) {
	return readWith(path, func(path string, src []byte) (*source.File, error) {
		return rubyfile.Parse(path, src, plugins...)
	}, plugins)
}

// rubyReader is how a file written in Ruby is read.
type rubyReader = func(path string, src []byte) (*source.File, error)

// readWith is readFile with the reader for the file itself; the files it
// includes are read as any other.
func readWith(path string, ruby rubyReader, plugins []string) (*source.File, error) {
	file, err := parse(path, ruby, plugins)
	if err != nil {
		return nil, err
	}
	// Included files may not include further ones.
	for _, rel := range file.Includes {
		included := filepath.Join(filepath.Dir(path), filepath.FromSlash(rel))
		if _, err := os.Stat(included); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		extra, err := parse(included, func(path string, src []byte) (*source.File, error) {
			return rubyfile.Parse(path, src, plugins...)
		}, plugins)
		if err != nil {
			return nil, err
		}
		file.Requirements = append(file.Requirements, extra.Requirements...)
		file.Configs = append(file.Configs, extra.Configs...)
		file.Warnings = append(file.Warnings, extra.Warnings...)
	}
	return file, nil
}

func parse(path string, ruby rubyReader, plugins []string) (*source.File, error) {
	src, err := read(path)
	if err != nil {
		return nil, err
	}
	var file *source.File
	if isHCL(path) {
		file, err = hclfile.Parse(path, src, plugins...)
	} else {
		file, err = ruby(path, src)
	}
	if err != nil {
		return nil, fmt.Errorf("read configuration: %w", err)
	}
	return file, nil
}

func isHCL(path string) bool { return strings.HasSuffix(strings.ToLower(path), ".hcl") }

func read(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open configuration: %w", err)
	}
	defer func() { _ = f.Close() }() // reading only
	src, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("read configuration: %w", err)
	}
	if len(src) > maxFileSize {
		return nil, source.Errorf(source.Pos{File: path}, "the file is larger than %d bytes", maxFileSize)
	}
	return src, nil
}

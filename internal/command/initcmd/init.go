// Package initcmd implements "vgo init".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package initcmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	store "github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/version"
)

const usage = "Usage: vgo init [options] [name [url]]"

// defaultOutput is the file written without --output (ADR-017).
const defaultOutput = "Vagrantfile.hcl"

// rubyNames are the files that vgo reads when there is no HCL one.
var rubyNames = []string{"Vagrantfile", "vagrantfile"}

const success = "A `%s` has been placed in this directory. You are now\n" +
	"ready to `vgo up` your first virtual environment! Please read\n" +
	"the comments in the file for more on how to configure it."

var (
	errExists = apperr.New("vagrantfile_exists",
		"`%{file}` already exists in this directory. Remove it before\n"+
			"running `vgo init`.").
		WithClass("Vagrant::Errors::VagrantfileExistsError")
	errWrite = apperr.New("vagrantfile_write_error",
		"The Vagrantfile could not be written: %{file}").
		WithClass("Vagrant::Errors::VagrantfileWriteError")
	errTemplateNotFound = apperr.New("vagrantfile_template_not_found",
		"The template file could not be found: %{path}").
		WithClass("Vagrant::Errors::VagrantfileTemplateNotFoundError")
	errRubyTemplate = apperr.New(apperr.CodeNotImplemented,
		"ERB templates are not implemented yet: %{path}\n"+
			"vgo writes Vagrantfile.hcl, so --template and VAGRANT_DEFAULT_TEMPLATE take\n"+
			"a Go template with {{.BoxName}}, {{.BoxURL}}, {{.BoxVersion}}, {{.Memory}},\n"+
			"{{.CPUs}} and {{quote}}.")
	errValue = apperr.New(apperr.CodeInvalidOptions, "%{what} cannot be used: %{reason}.")
)

// Command returns "vgo init".
func Command() cli.Command {
	return cli.Command{
		Name:     "init",
		Synopsis: "initializes a new Vagrant environment by creating a Vagrantfile",
		Primary:  true,
		Run:      run,
	}
}

// options is what the command line asked for.
type options struct {
	values          values
	output          string
	template        string
	force, minimal  bool
	ignoreDiskSpace bool
	// cpus and memory are what --cpus and --memory say, 0 if not given.
	cpus, memory int
}

func run(ctx context.Context, inv *cli.Invocation) (int, error) {
	var o options
	fs := pflag.NewFlagSet("init", pflag.ContinueOnError)
	fs.StringVar(&o.values.BoxVersion, "box-version", "", "Version of the box to add")
	fs.BoolVarP(&o.force, "force", "f", false, "Overwrite existing Vagrantfile")
	fs.BoolVarP(&o.minimal, "minimal", "m", false,
		"Use minimal Vagrantfile template (no help comments). Ignored with --template")
	fs.StringVar(&o.output, "output", defaultOutput, "Output path for the Vagrantfile. '-' for stdout")
	fs.StringVar(&o.template, "template", inv.Platform.Getenv("VAGRANT_DEFAULT_TEMPLATE"),
		"Path to a custom Vagrantfile template")
	fs.BoolVar(&o.ignoreDiskSpace, "ignore-disk-space", false, "Continue even if the disk looks too small")
	fs.IntVar(&o.memory, "memory", 0, "Memory of the machine in MB (default 1024, or what the box has if more)")
	fs.IntVar(&o.cpus, "cpus", 0, "CPUs of the machine (default 1, or what the box has if more)")
	args, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	if len(args) > 2 || o.output == "" {
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}
	if fs.Changed("memory") && (o.memory < minMemoryMB || o.memory > maxMemoryMB) {
		return 1, errValue.With("what", "--memory").
			With("reason", fmt.Sprintf("give a number from %d to %d", minMemoryMB, maxMemoryMB))
	}
	if fs.Changed("cpus") && (o.cpus < 1 || o.cpus > maxCPUs) {
		return 1, errValue.With("what", "--cpus").With("reason", fmt.Sprintf("give a number from 1 to %d", maxCPUs))
	}
	o.values.BoxName = "base"
	if len(args) > 0 {
		o.values.BoxName = args[0]
	}
	if len(args) > 1 {
		o.values.BoxURL = args[1]
	}
	if err := check(inv, o.values); err != nil {
		return 1, err
	}
	if err := create(ctx, inv, o); err != nil {
		return 1, err
	}
	return 0, nil
}

// check refuses what "vgo validate" would refuse in the written file.
func check(inv *cli.Invocation, v values) error {
	for what, value := range map[string]string{"The box name": v.BoxName, "The box URL": v.BoxURL, "--box-version": v.BoxVersion} {
		if !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
			return errValue.With("what", what).With("reason", "it holds a control character or is not text")
		}
	}
	if v.BoxName == "" {
		return errValue.With("what", "The box name").With("reason", "it is empty")
	}
	if v.BoxVersion != "" {
		if _, err := version.ParseRequirement(v.BoxVersion); err != nil {
			return errValue.With("what", "--box-version").With("reason", "it is not a version constraint such as \">= 1.0\"")
		}
	}
	// The box store knows which names a box can have.
	home, err := state.NewHome(inv.Platform)
	if err != nil {
		return err //nolint:wrapcheck // already names the directory
	}
	boxes := store.New(store.Options{Home: home, Platform: inv.Platform})
	if _, _, err := boxes.Find(store.Query{Name: v.BoxName}); errors.Is(err, store.ErrInvalidName) {
		return err //nolint:wrapcheck // already a message for the user
	}
	return nil
}

func create(ctx context.Context, inv *cli.Invocation, o options) error {
	if o.output == "-" {
		if err := chooseSize(ctx, inv, &o); err != nil {
			return err
		}
		contents, err := contents(inv, o)
		if err != nil {
			return err
		}
		inv.UI.Info(contents)
		return nil
	}

	cwd, err := workingDirectory(inv)
	if err != nil {
		return err
	}
	path := o.output
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	shadowed, err := refuse(cwd, path, o)
	if err != nil {
		return err
	}
	if err = chooseSize(ctx, inv, &o); err != nil {
		return err
	}
	text, err := contents(inv, o)
	if err != nil {
		return err
	}
	if err := checkDisk(ctx, inv, o.values, o.ignoreDiskSpace); err != nil {
		return err
	}
	if err := write(path, text, o.force); err != nil {
		return err
	}

	name := filepath.Base(path)
	for _, other := range shadowed {
		inv.UI.Warn(fmt.Sprintf("Warning: %s is still there. vgo reads %s and ignores it.", other, name))
	}
	if chosen := inv.Platform.Getenv("VAGRANT_VAGRANTFILE"); chosen != "" && chosen != name {
		inv.UI.Warn(fmt.Sprintf("Warning: VAGRANT_VAGRANTFILE is set, so vgo reads %s and not %s.", chosen, name))
	}
	inv.UI.Info(fmt.Sprintf(success, name))
	return nil
}

// refuse stops at a file that must not be overwritten. A Ruby Vagrantfile next
// to the default output counts too, as the new file would take its place; with
// --force the names of those are returned.
func refuse(cwd, path string, o options) (shadowed []string, err error) {
	if o.force {
		if o.output == defaultOutput {
			for _, name := range rubyNames {
				if exists(filepath.Join(cwd, name)) {
					return []string{name}, nil
				}
			}
		}
		return nil, nil
	}
	if exists(path) {
		return nil, errExists.With("file", filepath.Base(path))
	}
	if o.output == defaultOutput {
		for _, name := range rubyNames {
			if exists(filepath.Join(cwd, name)) {
				return nil, errExists.With("file", name)
			}
		}
	}
	return nil, nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// contents renders the template that was asked for.
func contents(inv *cli.Invocation, o options) (string, error) {
	if o.template == "" {
		if o.minimal {
			return render("minimal", minimalTemplate, o.values)
		}
		text, err := render("full", fullTemplate, o.values)
		return strings.ReplaceAll(text, exampleMark, "#"), err
	}
	path := o.template
	if strings.HasSuffix(strings.ToLower(path), ".erb") {
		return "", errRubyTemplate.With("path", path)
	}
	if !filepath.IsAbs(path) {
		cwd, err := workingDirectory(inv)
		if err != nil {
			return "", err
		}
		path = filepath.Join(cwd, path)
	}
	source, err := os.ReadFile(path) // #nosec G304 -- the user named the template
	if errors.Is(err, fs.ErrNotExist) {
		return "", errTemplateNotFound.With("path", path)
	}
	if err != nil {
		return "", fmt.Errorf("read the template: %w", err)
	}
	if strings.Contains(string(source), "<%") {
		return "", errRubyTemplate.With("path", path)
	}
	// A size that the template leaves out would be lost.
	for flag, field := range map[string]struct {
		given int
		name  string
	}{"--memory": {o.memory, ".Memory"}, "--cpus": {o.cpus, ".CPUs"}} {
		if field.given != 0 && !strings.Contains(string(source), field.name) {
			return "", errValue.With("what", flag).With("reason", "the template does not use {{"+field.name+"}}")
		}
	}
	return render(filepath.Base(path), string(source), o.values)
}

// workingDirectory is the directory the command is about, VAGRANT_CWD if set.
func workingDirectory(inv *cli.Invocation) (string, error) {
	wd, err := inv.Platform.Getwd()
	if err != nil {
		return "", fmt.Errorf("find the working directory: %w", err)
	}
	cwd := inv.Platform.Getenv("VAGRANT_CWD")
	if cwd == "" {
		return wd, nil
	}
	if !filepath.IsAbs(cwd) {
		cwd = filepath.Join(wd, cwd)
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return "", load.ErrNoWorkingDirectory.With("cwd", cwd)
	}
	return filepath.Clean(cwd), nil
}

// write creates the file. With force an existing one is removed first, so that a
// link is replaced and not followed.
func write(path, text string, force bool) (err error) {
	failed := errWrite.With("file", path)
	if force {
		if info, statErr := os.Lstat(path); statErr == nil && info.IsDir() {
			return failed.Wrap(errors.New("it is a directory"))
		}
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			return failed.Wrap(removeErr)
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) // #nosec G302 G304 -- a project file the user named
	if errors.Is(err, fs.ErrExist) {
		return errExists.With("file", filepath.Base(path))
	}
	if err != nil {
		return failed.Wrap(err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && err == nil {
			err = failed.Wrap(closeErr)
		}
	}()
	if _, err := f.WriteString(text); err != nil {
		return failed.Wrap(err)
	}
	return nil
}

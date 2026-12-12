// Package packagecmd implements "vgo package".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package packagecmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo package [options] [name|id]"

// baseProvider is the provider "--base" asks, as Vagrant's does.
const baseProvider = "virtualbox"

// ErrBaseUnsupported reports that no provider can package a machine by name.
var ErrBaseUnsupported = apperr.New(apperr.CodeUnsupported,
	"--base needs the VirtualBox provider, which cannot package such a machine here.")

// Command returns "vgo package".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:        "package",
		Synopsis:    "packages a running vagrant environment into a box",
		Primary:     true,
		StopsSafely: true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

// options is the command line.
type options struct {
	base, output, info, vagrantfile string
	include                         []string
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	var o options
	fs := pflag.NewFlagSet("package", pflag.ContinueOnError)
	fs.StringVar(&o.base, "base", "", "Name of a VM in VirtualBox to package as a base box (VirtualBox Only)")
	fs.StringVar(&o.output, "output", "package.box", "Name of the file to output")
	fs.StringSliceVar(&o.include, "include", nil, "Comma separated additional files to package with the box")
	fs.StringVar(&o.info, "info", "", "Path to a custom info.json file containing additional box information")
	fs.StringVar(&o.vagrantfile, "vagrantfile", "", "Vagrantfile to package with the box")
	names, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	// A name beside --base, a second name and an empty value would be ignored.
	empty := slices.Contains(o.include, "")
	fs.Visit(func(f *pflag.Flag) {
		empty = empty || f.Value.String() == "" || f.Value.String() == "[]"
	})
	if empty || len(names) > 1 || (o.base != "" && len(names) > 0) {
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}
	req, err := request(inv, o)
	if err != nil {
		return 1, err
	}
	if o.base != "" {
		err = packageBase(ctx, inv, registry, o.base, req)
	} else {
		err = packageMachine(ctx, inv, registry, names, req)
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

// request makes the paths of the command line absolute.
func request(inv *cli.Invocation, o options) (core.PackageRequest, error) {
	cwd, err := inv.Platform.Getwd()
	if err != nil {
		return core.PackageRequest{}, fmt.Errorf("find the working directory: %w", err)
	}
	absolute := func(path string) string {
		switch {
		case path == "":
			return ""
		case filepath.IsAbs(path):
			return filepath.Clean(path)
		case os.IsPathSeparator(path[0]): // on Windows, from the root of the drive
			return filepath.Join(filepath.VolumeName(cwd)+string(filepath.Separator), path)
		}
		return filepath.Join(cwd, path)
	}
	req := core.PackageRequest{
		Output: absolute(o.output), Info: absolute(o.info), Vagrantfile: absolute(o.vagrantfile),
	}
	for _, file := range o.include {
		// As in Vagrant, a relative path is kept inside the box and of a full one
		// only the name.
		dest := filepath.Clean(file)
		if filepath.IsAbs(file) {
			dest = filepath.Base(dest)
		}
		req.Include = append(req.Include, core.PackageFile{Source: absolute(file), Dest: dest})
	}
	return req, nil
}

func packageMachine(ctx context.Context, inv *cli.Invocation, registry core.Registry, names []string,
	req core.PackageRequest,
) error {
	selected, err := project.Select(ctx, inv, registry, names, core.TargetOptions{Single: true})
	if err != nil {
		return err //nolint:wrapcheck // already a message for the user
	}
	// Single gives exactly one machine.
	return selected.Machines[0].Action(ctx, "package", func(r *action.Run) { //nolint:wrapcheck // already a message for the user
		core.PackageKey.Set(r, req)
	})
}

// packageBase needs no project: the machine is one vgo did not make.
func packageBase(ctx context.Context, inv *cli.Invocation, registry core.Registry, name string,
	req core.PackageRequest,
) error {
	d, ok := registry.Provider(baseProvider)
	if !ok || d.PackageBase == nil {
		return ErrBaseUnsupported
	}
	// No action runs that would watch for Ctrl-C, and only reading is stopped.
	stoppable, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-inv.Interrupt:
			cancel()
		case <-stoppable.Done():
		}
	}()
	err := d.PackageBase(stoppable, name, req, inv.UI)
	if err != nil && stoppable.Err() != nil {
		return action.ErrInterrupted.Wrap(err)
	}
	return err //nolint:wrapcheck // already a message for the user
}

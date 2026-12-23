// Package upload implements "vgo upload".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package upload

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo upload [options] <source> [destination] [name|id]"

// The kinds of compression.
const (
	tgz = "tgz"
	zip = "zip"
)

var (
	errSourceMissing = apperr.New("upload_source_missing",
		"The source path provided for upload cannot be found. Please validate\n"+
			"the source location for upload an try again.\n\n  Source Path: %{source}").
		WithClass("Vagrant::Errors::UploadSourceMissing")
	errCompressionType = apperr.New("upload_invalid_compression_type",
		"The compression type requested for upload (`%{type}`) is not a\n"+
			"supported value. Try uploading again using a valid compression\n"+
			"type.\n\n  Supported types: tgz, zip").
		WithClass("Vagrant::Errors::UploadInvalidCompressionType")
	errTemporaryDestination = apperr.New(apperr.CodeInvalidOptions,
		"--temporary chooses the destination itself; leave %{destination} out.").
		WithClass("Vagrant::Errors::CLIInvalidUsage")
	errUsage = apperr.New(apperr.CodeInvalidOptions, "%{help}").
			WithClass("Vagrant::Errors::CLIInvalidUsage")
	errNeedsPOSIX = apperr.New(apperr.CodeNotImplemented,
		"--temporary and --compress are not implemented for a Windows guest yet; upload\n"+
			"without them.")
	errGuestCommand = apperr.New("upload_guest_command_failed",
		"A command in the guest to finish the upload ended with status %{status}: %{output}")
)

// options is what the command line asked for.
type options struct {
	temporary   bool
	compression string // "", tgz or zip
}

// Command returns "vgo upload". connect and detect are how the machine is
// reached.
func Command(registry core.Registry, connect project.Connector, detect project.GuestDetector) cli.Command {
	return cli.Command{
		Name:        "upload",
		Synopsis:    "upload to machine via communicator",
		StopsSafely: false,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry, connect, detect)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry,
	connect project.Connector, detect project.GuestDetector,
) (int, error) {
	fs := pflag.NewFlagSet("upload", pflag.ContinueOnError)
	temporary := fs.BoolP("temporary", "t", false, "Upload source to temporary directory")
	compress := fs.BoolP("compress", "c", false, "Use gzip compression for upload")
	kind := fs.StringP("compression-type", "C", "", "Type of compression to use (tgz, zip)")
	args, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	if len(args) < 1 || len(args) > 3 {
		return 1, errUsage.With("help", usage)
	}
	o := options{temporary: *temporary}
	switch {
	case fs.Changed("compression-type"):
		o.compression = *kind
		if o.compression != tgz && o.compression != zip {
			return 1, errCompressionType.With("type", o.compression)
		}
	case *compress:
		o.compression = tgz
	}
	// On Windows a trailing "\" escapes the closing quote, which then ends up
	// in the argument.
	source := strings.TrimRight(args[0], `"'`)
	info, err := os.Stat(source)
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return 1, errSourceMissing.With("source", source)
	}

	finder := project.NewFinder(inv, registry)
	var destination, guest string
	switch len(args) {
	case 3:
		destination, guest = args[1], args[2]
	case 2:
		created, createdErr := isCreated(ctx, finder, args[1])
		if createdErr != nil {
			return 1, createdErr
		}
		if created {
			guest = args[1]
		} else {
			destination = args[1]
		}
	}
	if o.temporary && destination != "" {
		return 1, errTemporaryDestination.With("destination", destination)
	}
	if destination == "" {
		absolute, absErr := filepath.Abs(source)
		if absErr != nil {
			return 1, fmt.Errorf("find the name of %s: %w", source, absErr)
		}
		destination = filepath.Base(absolute)
	}

	var names []string
	if guest != "" {
		names = []string{guest}
	}
	sel, err := finder.Select(ctx, names, core.TargetOptions{Single: true})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	// Single gives exactly one machine.
	destination, err = transfer(ctx, inv, sel.Machines[0], connect, detect, o, source, destination, info.IsDir())
	if err != nil {
		return 1, err
	}
	inv.UI.Info("Upload has completed successfully!\n\n  Source: " + source + "\n  Destination: " + destination)
	return 0, nil
}

// isCreated says whether name is a machine of this directory that exists, which
// makes the second argument a machine and not a destination. As in Vagrant, an
// ID of the global index counts only as the third argument.
func isCreated(ctx context.Context, finder *project.Finder, name string) (bool, error) {
	p, err := finder.Local()
	// Outside a project the machine can only come by its ID, after this.
	if errors.Is(err, load.ErrNoEnvironment) {
		return false, nil
	}
	if err != nil {
		return false, err //nolint:wrapcheck // already a message for the user
	}
	if !slices.Contains(p.MachineNames(), name) {
		return false, nil
	}
	m, err := p.Machine(ctx, name, "")
	if err != nil {
		return false, err //nolint:wrapcheck // already a message for the user
	}
	return m.ID() != "", nil
}

// transfer uploads source and returns where it went.
func transfer(ctx context.Context, inv *cli.Invocation, m *core.Machine,
	connect project.Connector, detect project.GuestDetector,
	o options, source, destination string, directory bool,
) (_ string, err error) {
	st, err := m.State(ctx)
	switch {
	case err != nil:
		return "", err //nolint:wrapcheck // already names the machine
	case st.ID == core.StateNotCreated:
		return "", project.ErrVMNotCreated
	case st.ID != project.Running:
		return "", project.ErrVMNotRunning
	}
	c, err := project.Connect(inv, m, connect)
	if err != nil {
		return "", err //nolint:wrapcheck // already names the machine
	}
	defer func() {
		if closeErr := c.Close(); err == nil && closeErr != nil {
			err = fmt.Errorf("close the connection to machine %q: %w", m.Name(), closeErr)
		}
	}()
	if m.Config().UsesWinRM() && (o.temporary || o.compression != "") {
		return "", errNeedsPOSIX
	}

	if o.temporary || o.compression != "" {
		// The commands below need a POSIX system, which this makes sure of.
		if _, err = detect(ctx, c, m.Config().VM.Guest.V); err != nil {
			return "", fmt.Errorf("detect the guest system of machine %q: %w", m.Name(), err)
		}
	}
	if o.temporary {
		if destination, err = temporaryPath(ctx, c, destination, directory); err != nil {
			return "", err
		}
	}
	if o.compression != "" {
		return destination, compressed(ctx, inv, c, o.compression, source, destination, directory)
	}
	inv.UI.Info("Uploading " + source + " to " + destination)
	from := source
	if m.Config().UsesWinRM() {
		destination = strings.ReplaceAll(destination, `\`, "/")
	}
	// The contents of a directory go to the destination, not the directory
	// into it.
	if directory && !strings.HasSuffix(from, ".") {
		from = strings.TrimRight(filepath.ToSlash(from), "/") + "/."
	}
	return destination, c.Upload(ctx, from, destination) //nolint:wrapcheck // the communicator says what failed
}

// execute runs a command in the guest and returns what it printed.
func execute(ctx context.Context, c core.Communicator, line string) (string, error) {
	var out, said bytes.Buffer
	status, err := c.Execute(ctx, core.GuestCommand{Line: line, Stdout: &out, Stderr: &said})
	if err != nil {
		return "", err //nolint:wrapcheck // the communicator says what failed
	}
	if status != 0 {
		return "", errGuestCommand.With("status", status).With("output", strings.TrimSpace(said.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// temporaryPath makes a new directory in the guest and returns it, or for a file
// the place in it that keeps the name of the file.
func temporaryPath(ctx context.Context, c core.Communicator, name string, directory bool) (string, error) {
	dir, err := execute(ctx, c, "mktemp -d /tmp/vagrant-upload-XXXXXX")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(dir, "/") {
		return "", errGuestCommand.With("status", 0).With("output", "mktemp named no directory")
	}
	if directory {
		return dir, nil
	}
	return path.Join(dir, path.Base(name)), nil
}

// quote makes s one word of a POSIX shell. A leading "~" stays the home
// directory.
func quote(s string) string {
	if s == "~" {
		return `"$HOME"`
	}
	prefix := ""
	if rest, ok := strings.CutPrefix(s, "~/"); ok {
		prefix, s = `"$HOME"/`, rest
	}
	return prefix + "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// compressed uploads an archive of source and unpacks it at destination.
func compressed(ctx context.Context, inv *cli.Invocation, c core.Communicator,
	kind, source, destination string, directory bool,
) (err error) {
	inv.UI.Info("Compressing " + source + " to " + kind + " for upload...")
	name := filepath.Base(source)
	archive, err := pack(kind, source, name, directory)
	if err != nil {
		return err
	}
	defer func() {
		if removeErr := os.Remove(archive); removeErr != nil && err == nil {
			err = fmt.Errorf("remove the archive: %w", removeErr)
		}
	}()

	remote, err := temporaryPath(ctx, c, "upload."+kind, false)
	if err != nil {
		return err
	}
	staging := path.Dir(remote)
	defer func() {
		_, removeErr := execute(context.WithoutCancel(ctx), c, "rm -rf -- "+quote(staging))
		err = errors.Join(err, removeErr)
	}()

	inv.UI.Info("Uploading " + archive + " to " + remote)
	if err = c.Upload(ctx, archive, remote); err != nil {
		return err //nolint:wrapcheck // the communicator says what failed
	}
	inv.UI.Info("Decompressing " + kind + " upload to " + destination + "...")

	unpack := func(into string) string {
		if kind == zip {
			return "unzip -q -o " + quote(remote) + " -d " + into
		}
		return "tar -C " + into + " -xzf " + quote(remote)
	}
	if directory {
		_, err = execute(ctx, c, "mkdir -p -- "+quote(destination)+" && "+unpack(quote(destination)))
		return err
	}
	// The archive holds the file under its own name.
	content := quote(path.Join(staging, "content"))
	target := destination
	if strings.HasSuffix(target, "/") || target == "~" {
		target = path.Join(target, name)
	}
	_, err = execute(ctx, c, "mkdir -- "+content+" && "+unpack(content)+
		` && mkdir -p -- "$(dirname -- `+quote(target)+`)" && mv -f -- `+
		quote(path.Join(staging, "content", name))+" "+quote(target))
	return err
}

// Package driver runs VBoxManage, the command line of VirtualBox. It finds the
// program, checks its version and reads what it prints.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package driver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
)

// The version lists follow plugins/providers/virtualbox/driver/meta.rb.
var supported = []string{
	"4.0", "4.1", "4.2", "4.3", "5.0", "5.1", "5.2", "6.0", "6.1", "7.0", "7.1", "7.2",
}

const (
	brokenVersion = "4.2.14"
	// attempts is how often a command that may fail for a moment is run.
	attempts = 3
	// retryDelay is the pause between two of them.
	retryDelay = time.Second
	// startLimit is how long VBoxManage may take to start a machine, over all
	// attempts. Reading a large saved state from a slow disk takes minutes.
	startLimit = 10 * time.Minute
	// outputWait is how long vgo waits for the output of a VBoxManage that has
	// ended or was stopped. A program it started can hold the output open.
	outputWait = 10 * time.Second
)

// SupportedVersions returns the major and minor versions vgo can drive.
func SupportedVersions() []string { return slices.Clone(supported) }

// Supported reports whether vgo can drive the version.
func Supported(version string) bool {
	return slices.ContainsFunc(supported, func(p string) bool { return strings.HasPrefix(version, p) })
}

// Broken reports whether the version is one that cannot work at all.
func Broken(version string) bool { return strings.HasPrefix(version, brokenVersion) }

// ParseVersion reads output of "VBoxManage --version" such as "4.1.8r1234_OSE".
func ParseVersion(output string) string {
	for line := range strings.Lines(output) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "WARNING:") {
			continue
		}
		line, _, _ = strings.Cut(line, "_")
		line, _, _ = strings.Cut(line, "r")
		return line
	}
	return ""
}

// Find returns the path of VBoxManage, following driver/base.rb, or "" when it
// is not found. isFile says whether a path is a regular file; nil asks the
// file system.
func Find(r process.Runner, p platform.Platform, isFile func(string) bool) string {
	if path, err := r.LookPath("VBoxManage"); err == nil {
		return path
	}
	if p.OS != "windows" {
		return ""
	}
	if isFile == nil {
		isFile = regularFile
	}
	list, ok := p.LookupEnv("VBOX_INSTALL_PATH")
	if !ok {
		list = p.Getenv("VBOX_MSI_INSTALL_PATH")
	}
	var dirs []string
	for dir := range strings.SplitSeq(list, ";") {
		if dir != "" {
			dirs = append(dirs, dir)
		}
	}
	drive := p.Getenv("SYSTEMDRIVE")
	if drive == "" {
		drive = "C:"
	}
	dirs = append(dirs,
		drive+"/Program Files/Oracle/VirtualBox",
		drive+"/Program Files (x86)/Oracle/VirtualBox")
	if programs := p.Getenv("PROGRAMFILES"); programs != "" {
		dirs = append(dirs, programs+"/Oracle/VirtualBox")
	}
	for _, dir := range dirs {
		if path := filepath.Join(dir, "VBoxManage.exe"); isFile(path) {
			return path
		}
	}
	return ""
}

func regularFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return info.Mode().IsRegular()
}

// Options is what a Driver is made of.
type Options struct {
	Runner   process.Runner // required
	Platform platform.Platform
	// Scrub removes secrets from what is put into errors. Nil changes nothing.
	Scrub func(string) string
	// Wait pauses between two attempts. Nil really waits.
	Wait func(ctx context.Context, d time.Duration) error
	// Logger gets every run of VBoxManage at the debug level. Nil logs nothing.
	Logger *slog.Logger
}

// Driver runs VBoxManage. It is safe for use by several goroutines.
type Driver struct {
	runner  process.Runner
	path    string
	version string
	scrub   func(string) string
	wait    func(context.Context, time.Duration) error
	log     *slog.Logger
}

// Open finds VBoxManage and checks that its version can be driven.
func Open(ctx context.Context, o Options) (*Driver, error) {
	if o.Scrub == nil {
		o.Scrub = func(s string) string { return s }
	}
	if o.Wait == nil {
		o.Wait = Sleep
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	d := &Driver{runner: o.Runner, scrub: o.Scrub, wait: o.Wait, log: o.Logger}
	if d.path = Find(o.Runner, o.Platform, nil); d.path == "" {
		return nil, ErrNotDetected
	}

	var res process.Result
	// VBoxManage sometimes prints nothing, so Vagrant asks up to three times.
	for range attempts {
		var err error
		if res, err = d.run(ctx, d.command("--version")); err != nil {
			return nil, ErrNotDetected.Wrap(err)
		}
		if len(strings.TrimSpace(string(res.Stdout))) > 0 {
			break
		}
	}
	all := string(res.Stdout) + string(res.Stderr)
	lower := strings.ToLower(all)
	switch {
	case strings.Contains(lower, "vboxdrv kernel module is not loaded"),
		strings.Contains(lower, "virtualbox kernel modules are not loaded"):
		return nil, ErrKernelModule
	case strings.Contains(all, "Please install"):
		return nil, ErrInstallIncomplete
	}
	d.version = ParseVersion(string(res.Stdout))
	switch {
	case res.ExitCode != 0 || d.version == "":
		return nil, ErrNotDetected.Wrap(d.failure([]string{"--version"}, res))
	case Broken(d.version):
		return nil, ErrBrokenVersion
	case !Supported(d.version):
		return nil, ErrInvalidVersion.With("version", d.version).
			With("supported_versions", strings.Join(supported, ", "))
	}
	return d, nil
}

// Version returns the version of VirtualBox, such as "7.2.2".
func (d *Driver) Version() string { return d.version }

// Sleep waits for d, or less when ctx is done.
func Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait: %w", ctx.Err())
	case <-t.C:
		return nil
	}
}

// command is one run of VBoxManage. It is shielded so that the first Ctrl-C
// does not stop VBoxManage half way; cancelling the context still does.
func (d *Driver) command(args ...string) process.Command {
	return process.Command{Path: d.path, Args: args, Env: []string{"LANG=C"}, Shield: true, WaitDelay: outputWait}
}

// run runs VBoxManage. The log says when it starts and when it ends, so that a
// run that never ends can be seen.
func (d *Driver) run(ctx context.Context, c process.Command) (process.Result, error) {
	log := d.log.With("command", d.scrub(strings.Join(c.Args, " ")))
	log.DebugContext(ctx, "VBoxManage starts")
	begin := time.Now()
	res, err := d.runner.Run(ctx, c)
	took := time.Since(begin).Round(time.Millisecond)
	if err != nil {
		log.DebugContext(ctx, "VBoxManage did not finish", "took", took, "error", d.scrub(err.Error()))
		return res, err //nolint:wrapcheck // the callers say what failed
	}
	log.DebugContext(ctx, "VBoxManage ends", "took", took, "exit", res.ExitCode)
	return res, nil
}

// errorText is how VBoxManage reports an error even when it exits with zero.
var errorText = regexp.MustCompile(`VBoxManage([.a-z]+?): error:`)

// check reports why a run of VBoxManage failed, or nil.
func (d *Driver) check(args []string, res process.Result) error {
	stderr := string(res.Stderr)
	switch {
	case res.ExitCode == 126:
		return ErrNotDetected.Wrap(d.failure(args, res))
	case res.ExitCode != 0:
		return d.failure(args, res)
	case strings.Contains(strings.ToLower(stderr), "failed to open /dev/vboxnetctl"):
		return ErrKernelModule
	case errorText.MatchString(stderr):
		return d.failure(args, res)
	}
	return nil
}

func (d *Driver) failure(args []string, res process.Result) error {
	return ErrCommand.With("command", d.scrub("VBoxManage "+strings.Join(args, " "))).
		With("stderr", d.scrub(strings.TrimSpace(unixLines(string(res.Stderr)))))
}

func unixLines(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// once runs VBoxManage and returns what it printed.
func (d *Driver) once(ctx context.Context, args ...string) (string, error) {
	res, err := d.run(ctx, d.command(args...))
	if err != nil {
		return "", fmt.Errorf("run VBoxManage: %w", err)
	}
	if err := d.check(args, res); err != nil {
		return "", err
	}
	return unixLines(string(res.Stdout)), nil
}

// retry is once for a command that can be repeated: VirtualBox fails now and
// then when it is busy with the same machine.
func (d *Driver) retry(ctx context.Context, args ...string) (out string, err error) {
	for n := 1; ; n++ {
		out, err = d.once(ctx, args...)
		if err == nil || n == attempts || !errors.Is(err, ErrCommand) || notFound(err) {
			return out, err
		}
		if waitErr := d.wait(ctx, retryDelay); waitErr != nil {
			return "", errors.Join(waitErr, err)
		}
	}
}

// notFound reports whether VBoxManage failed because a machine is not there.
func notFound(err error) bool {
	return errors.Is(err, ErrCommand) && strings.Contains(err.Error(), "VBOX_E_OBJECT_NOT_FOUND")
}

// stream runs VBoxManage once and copies its standard error to w as it arrives.
func (d *Driver) stream(ctx context.Context, w io.Writer, args ...string) error {
	var stderr strings.Builder
	c := d.command(args...)
	c.Stderr = io.MultiWriter(&stderr, w)
	res, err := d.run(ctx, c)
	if err != nil {
		return fmt.Errorf("run VBoxManage: %w", err)
	}
	res.Stderr = []byte(stderr.String())
	return d.check(args, res)
}

package pluginstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/pluginhost"
	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/state"
)

// programName is what the program of a plugin is called. It has to run on this
// computer, so the real system decides, not Options.Platform.
func programName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

// Install adds the plugin in source, which is the directory of a Go project or a
// built program, and replaces an installed plugin of the same name. It runs the
// program to learn what it provides; log receives what that prints. A failed
// install changes nothing that was installed.
func (s *Store) Install(ctx context.Context, source string, log func(string)) (_ Plugin, replaced bool, err error) {
	fail := func(reason string) error {
		return ErrInstall.With("source", source).With("reason", reason)
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return Plugin{}, false, fail(err.Error())
	}
	info, err := os.Stat(source) //nolint:gosec // what the user asks to install
	if errors.Is(err, fs.ErrNotExist) {
		return Plugin{}, false, fail("there is no such file or directory")
	}
	if err != nil {
		return Plugin{}, false, fail(err.Error())
	}

	home, err := s.home()
	if err != nil {
		return Plugin{}, false, err
	}
	dir, err := home.Ensure(dirName)
	if err != nil {
		return Plugin{}, false, err //nolint:wrapcheck // already a message for the user
	}
	staging, err := os.MkdirTemp(dir, stagingPattern)
	if err != nil {
		return Plugin{}, false, fail(err.Error())
	}
	defer func() {
		// After a successful install it is gone already.
		if removeErr := removeAll(staging); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("remove %s: %w", staging, removeErr))
		}
	}()

	candidate := filepath.Join(staging, programName("candidate"))
	switch {
	case info.IsDir():
		err = s.build(ctx, source, candidate)
	case info.Mode().IsRegular():
		if copyErr := copyProgram(source, candidate); copyErr != nil {
			err = fail(copyErr.Error())
		}
	default:
		err = fail("it is neither a directory nor a file")
	}
	if err != nil {
		return Plugin{}, false, err
	}

	description, err := describe(ctx, source, candidate, log)
	if err != nil {
		return Plugin{}, false, err
	}
	if err = valid(description); err != nil {
		return Plugin{}, false, fail(err.Error())
	}
	if err = conflict(description, nil); err != nil {
		return Plugin{}, false, err
	}

	p := Plugin{Description: description, Program: programName("vgo-plugin-" + description.Name)}
	if err = rename(candidate, filepath.Join(staging, p.Program)); err != nil {
		return Plugin{}, false, fail(err.Error())
	}
	record, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return Plugin{}, false, fail(err.Error())
	}
	if err = state.WriteFileAtomic(filepath.Join(staging, RecordName), append(record, '\n'), 0o600); err != nil {
		return Plugin{}, false, fail(err.Error())
	}

	// From here on only one process at a time: what the others provide must not
	// change between the check and the move.
	lock, err := home.Lock(ctx, lockName)
	if err != nil {
		return Plugin{}, false, fail(err.Error())
	}
	defer func() { err = errors.Join(err, lock.Unlock()) }()

	others, _, err := s.List()
	if err != nil {
		return Plugin{}, false, err
	}
	if err = conflict(description, others); err != nil {
		return Plugin{}, false, err
	}
	removeLeftovers(dir)
	p.dir = filepath.Join(dir, p.Name)
	replaced, err = move(staging, p.dir)
	if err != nil {
		return Plugin{}, false, fail(err.Error())
	}
	return p, replaced, nil
}

// build compiles the Go project in source into the file output.
func (s *Store) build(ctx context.Context, source, output string) error {
	goTool, err := s.o.Runner.LookPath("go")
	if err != nil {
		return ErrNoGo.Wrap(err)
	}
	result, err := s.o.Runner.Run(ctx, process.Command{
		Path: goTool,
		Args: []string{"build", "-o", output, "."},
		Dir:  source,
		// The program has to run here, whatever the environment builds for.
		Env: []string{"GOOS=" + runtime.GOOS, "GOARCH=" + runtime.GOARCH},
	})
	if err != nil {
		return ErrBuild.With("source", source).With("output", err.Error()).Wrap(ctx.Err())
	}
	if result.ExitCode != 0 {
		said := strings.TrimSpace(string(result.Stderr) + string(result.Stdout))
		return ErrBuild.With("source", source).With("output", said)
	}
	// A package that is not "main" builds into a library.
	if library, err := isArchive(output); err != nil || library {
		return ErrBuild.With("source", source).
			With("output", "the directory does not hold a program (package main)")
	}
	return nil
}

func isArchive(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, fmt.Errorf("open the program: %w", err)
	}
	start := make([]byte, 8)
	n, readErr := io.ReadFull(f, start)
	if errors.Is(readErr, io.ErrUnexpectedEOF) || errors.Is(readErr, io.EOF) {
		readErr = nil
	}
	return bytes.Equal(start[:n], []byte("!<arch>\n")), errors.Join(readErr, f.Close())
}

// copyProgram copies a built plugin and makes the copy a program.
func copyProgram(from, to string) (err error) {
	in, err := os.Open(from) //nolint:gosec // the program the user asks to install
	if err != nil {
		return fmt.Errorf("read the program: %w", err)
	}
	defer func() { err = errors.Join(err, in.Close()) }()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700) // #nosec G302 -- a program of its owner
	if err != nil {
		return fmt.Errorf("copy the program: %w", err)
	}
	_, copyErr := io.Copy(out, in)
	if err := errors.Join(copyErr, out.Sync(), out.Close()); err != nil {
		return fmt.Errorf("copy the program: %w", err)
	}
	return nil
}

// describe runs the program once and returns what it says about itself. Errors
// name source, not the copy that was run.
func describe(ctx context.Context, source, program string, log func(string)) (pluginproto.Description, error) {
	client, err := pluginhost.Start(ctx, pluginhost.Options{Path: program, Log: log})
	if err != nil {
		if e, ok := errors.AsType[*apperr.Error](err); ok {
			if reason, ok := e.Data["reason"].(string); ok {
				e = e.With("reason", strings.ReplaceAll(reason, program, source))
			}
			return pluginproto.Description{}, e.With("path", source)
		}
		return pluginproto.Description{}, fmt.Errorf("ask the plugin in %s what it is: %w", source, err)
	}
	d := client.Description()
	if err := client.Close(); err != nil {
		return d, ErrInstall.With("source", source).With("reason", err.Error())
	}
	return d, nil
}

// move puts the directory from in the place of to. What was there stays if the
// move fails.
func move(from, to string) (replaced bool, err error) {
	if _, statErr := os.Lstat(to); errors.Is(statErr, fs.ErrNotExist) {
		return false, rename(from, to)
	} else if statErr != nil {
		return false, fmt.Errorf("look for the installed plugin: %w", statErr)
	}
	holder, old, err := setAside(to)
	if err != nil {
		return false, err
	}
	if err := rename(from, to); err != nil {
		return false, errors.Join(err, rename(old, to), os.Remove(holder))
	}
	// What cannot be deleted now is deleted by a later install or uninstall.
	_ = removeAll(holder)
	return true, nil
}

// setAside moves an installed plugin out of the way in one step, so that it is
// either there as a whole or not at all.
func setAside(dir string) (holder, now string, err error) {
	holder, err = os.MkdirTemp(filepath.Dir(dir), removedPrefix+"*")
	if err != nil {
		return "", "", fmt.Errorf("move the installed plugin: %w", err)
	}
	now = filepath.Join(holder, filepath.Base(dir))
	if err := rename(dir, now); err != nil {
		return "", "", errors.Join(
			fmt.Errorf("the installed plugin cannot be moved; is it running? %w", err), os.Remove(holder))
	}
	return holder, now, nil
}

// removeLeftovers deletes what an earlier run could not. The caller holds the
// lock. A failure leaves it for the next run.
func removeLeftovers(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), removedPrefix) {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// Uninstall removes an installed plugin, also one whose record is broken.
func (s *Store) Uninstall(ctx context.Context, name string) (err error) {
	missing := ErrNotInstalled.With("name", name)
	if !validName(name) {
		return missing
	}
	home, err := s.home()
	if err != nil {
		return err
	}
	// Looked for first, so that a mistyped name writes nothing.
	installed := filepath.Join(home.Dir(), dirName, name)
	if _, statErr := os.Lstat(installed); errors.Is(statErr, fs.ErrNotExist) {
		return missing
	}
	dir, err := home.Ensure(dirName)
	if err != nil {
		return err //nolint:wrapcheck // already a message for the user
	}
	lock, err := home.Lock(ctx, lockName)
	if err != nil {
		return fmt.Errorf("uninstall the plugin %q: %w", name, err)
	}
	defer func() { err = errors.Join(err, lock.Unlock()) }()

	removeLeftovers(dir)
	if _, statErr := os.Lstat(installed); errors.Is(statErr, fs.ErrNotExist) {
		return missing
	}
	holder, _, err := setAside(installed)
	if err != nil {
		return fmt.Errorf("uninstall the plugin %q: %w", name, err)
	}
	// The plugin is gone. A file that cannot be deleted now is deleted later.
	_ = removeAll(holder)
	return nil
}

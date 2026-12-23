// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

// What "docker-exec" shares with "docker-run" and "docker-logs".

package dockerexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/spf13/pflag"
	"golang.org/x/term"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

// provider is the name of the provider of Docker machines.
const provider = "docker"

// NotDocker is said of a machine that is not a container.
const NotDocker = "Not backed by Docker provider. Skipping."

// ErrNoTerminal reports "-t" without a terminal to read from.
var ErrNoTerminal = apperr.New("docker_tty_without_terminal",
	"-t needs a terminal to read from, and standard input is not one.\n"+
		"Leave out -t. In Git Bash, start vgo through winpty.")

// Split parts a command line at its first "--": own is the Invocation without
// what follows, which is the command for the container. split says whether
// there was a "--".
func Split(inv *cli.Invocation) (own cli.Invocation, command []string, split bool) {
	c := *inv
	i := slices.Index(inv.Args, "--")
	if i < 0 {
		return c, nil, false
	}
	c.Args = inv.Args[:i]
	if rest := inv.Args[i+1:]; len(rest) > 0 {
		command = slices.Clone(rest)
	}
	return c, command, true
}

// errNoSelection says that the machines of the project could not be read.
var errNoSelection = errors.New("docker: no machines were selected")

// Select returns the machines of a command that means Docker machines: one that
// does not exist yet is taken to be one, as Vagrant does. When a machine is up
// with another provider they are all taken as they are, so that the command can
// skip that one and say so.
func Select(ctx context.Context, inv *cli.Invocation, registry core.Registry,
	names []string, single bool,
) (*project.Selection, error) {
	finder := project.NewFinder(inv, registry)
	o := core.TargetOptions{Provider: provider, Single: single}
	sel, err := finder.Select(ctx, names, o)
	if errors.Is(err, core.ErrActiveDifferentProvider) {
		o.Provider = ""
		sel, err = finder.Select(ctx, names, o)
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // already a message for the user
	}
	if sel == nil {
		return nil, errNoSelection
	}
	return sel, nil
}

// Switch adds "-s, --name" and "--no-name", Vagrant's "-s, --[no-]name".
func Switch(fs *pflag.FlagSet, name, short string, def bool, usage string) *bool {
	v := fs.BoolP(name, short, def, usage+" (--no-"+name+" turns it off)")
	fs.Var(off{v}, "no-"+name, "")
	f := fs.Lookup("no-" + name)
	f.NoOptDefVal, f.Hidden = "true", true
	return v
}

// off is the "--no-" side of a Switch.
type off struct{ on *bool }

func (off) String() string { return "false" }
func (off) Type() string   { return "bool" }

func (o off) Set(text string) error {
	v, err := strconv.ParseBool(text)
	if err != nil {
		return fmt.Errorf("%q is not true or false: %w", text, err)
	}
	*o.on = !v
	return nil
}

// maxLine bounds what Lines holds of a line that does not end.
const maxLine = 64 << 10

// Lines is a writer that passes on whole lines, for output that is shown with
// the name of its machine. It is safe for use by several goroutines.
type Lines struct {
	mu   sync.Mutex
	emit func(line string)
	rest []byte
}

// NewLines returns a Lines that gives each line, without its end, to emit.
func NewLines(emit func(line string)) *Lines { return &Lines{emit: emit} }

// Write implements io.Writer.
func (l *Lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rest = append(l.rest, p...)
	for {
		i := bytes.IndexByte(l.rest, '\n')
		if i < 0 {
			break
		}
		l.emit(strings.TrimSuffix(string(l.rest[:i]), "\r"))
		l.rest = l.rest[i+1:]
	}
	for len(l.rest) > maxLine {
		l.emit(string(l.rest[:maxLine]))
		l.rest = l.rest[maxLine:]
	}
	return len(p), nil
}

// Flush passes on a last line that has no end.
func (l *Lines) Flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.rest) > 0 {
		l.emit(strings.TrimSuffix(string(l.rest), "\r"))
		l.rest = nil
	}
}

// Terminal is the local terminal, as "-t" needs it.
type Terminal interface {
	// IsTerminal reports whether r reads from a terminal.
	IsTerminal(r io.Reader) bool
	// MakeRaw puts the terminal of r into raw mode and returns how to restore
	// it.
	MakeRaw(r io.Reader) (restore func() error, err error)
}

// Local is the terminal vgo runs in.
type Local struct{}

func descriptor(r io.Reader) (int, bool) {
	f, ok := r.(interface{ Fd() uintptr })
	if !ok {
		return 0, false
	}
	return int(f.Fd()), true
}

// IsTerminal implements Terminal.
func (Local) IsTerminal(r io.Reader) bool {
	fd, ok := descriptor(r)
	return ok && term.IsTerminal(fd)
}

// MakeRaw implements Terminal.
func (Local) MakeRaw(r io.Reader) (func() error, error) {
	fd, ok := descriptor(r)
	if !ok {
		return nil, ErrNoTerminal
	}
	before, err := term.MakeRaw(fd)
	if err != nil {
		return nil, fmt.Errorf("put the terminal into raw mode: %w", err)
	}
	return func() error {
		if err := term.Restore(fd, before); err != nil {
			return fmt.Errorf("restore the terminal: %w", err)
		}
		return nil
	}, nil
}

// Size returns the size of the terminal that vgo writes to.
func (Local) Size() (columns, rows uint, ok bool) {
	for _, f := range []*os.File{os.Stdout, os.Stderr} {
		if w, h, err := term.GetSize(int(f.Fd())); err == nil && w > 0 && h > 0 {
			return uint(w), uint(h), true
		}
	}
	return 0, 0, false
}

// rawInput is the input of a program with a terminal. The terminal turns raw at
// the first read, when the program is attached: what is said before that, such
// as by the steps that create a container, keeps its line ends.
type rawInput struct {
	terminal Terminal
	in       io.Reader

	mu      sync.Mutex
	restore func() error
	closed  bool
	failed  error
}

// Read implements io.Reader.
func (r *rawInput) Read(p []byte) (int, error) {
	if err := r.enter(); err != nil {
		return 0, err
	}
	n, err := r.in.Read(p)
	// io.EOF has to stay as it is: readers compare with it.
	if errors.Is(err, io.EOF) {
		return n, io.EOF
	}
	if err != nil {
		return n, fmt.Errorf("read the input: %w", err)
	}
	return n, nil
}

func (r *rawInput) enter() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.closed:
		// A read that comes late must not turn the terminal raw again.
		return io.EOF
	case r.restore == nil && r.failed == nil:
		r.restore, r.failed = r.terminal.MakeRaw(r.in)
	}
	return r.failed
}

// close restores the terminal. It reports a failure to turn it raw too.
func (r *rawInput) close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.restore == nil {
		return r.failed
	}
	restore := r.restore
	r.restore = nil
	return restore()
}

// Connect gives a program in a container its streams.
//
// Without a terminal the program writes to stdout and stderr, and it reads from
// vgo's input only when c is interactive. With a terminal it writes to vgo's
// output as it is, and the local terminal is raw while the program reads from
// it; the returned context then also ends when vgo is told to stop, so that the
// terminal gets restored.
//
// done must be called, usually deferred. It restores the terminal and passes on
// what is left of a line.
func Connect(ctx context.Context, inv *cli.Invocation, t Terminal, c core.ContainerCommand,
	stdout, stderr io.Writer,
) (context.Context, core.Streams, func() error, error) {
	s := core.Streams{Stdout: stdout, Stderr: stderr}
	if c.TTY {
		s.Stdout, s.Stderr = inv.Stdout, inv.Stderr
		if sized, ok := t.(interface{ Size() (uint, uint, bool) }); ok {
			s.Size = sized.Size
		}
	}
	restore := func() error { return nil }
	stop := func() {}
	if c.Interactive && !c.Detach {
		s.Stdin = inv.Stdin
		// Without input the terminal stays as it is, so that Ctrl-C still ends
		// vgo.
		if c.TTY {
			if !t.IsTerminal(inv.Stdin) {
				return ctx, core.Streams{}, restore, ErrNoTerminal
			}
			raw := &rawInput{terminal: t, in: inv.Stdin}
			s.Stdin, restore = raw, raw.close
			ctx, stop = signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGHUP)
		}
	}
	return ctx, s, func() error {
		err := restore()
		stop()
		for _, w := range []io.Writer{stdout, stderr} {
			if lines, ok := w.(*Lines); ok {
				lines.Flush()
			}
		}
		return err
	}, nil
}

// Package processtest is a scripted process.Runner for tests.
package processtest

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/process"
)

// Response is what the fake returns for one command line.
type Response struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Err      error
}

// Fake runs nothing. Commands are matched on "name arg1 arg2", where name is the
// Command.Path given to Run. An unexpected command is an error.
type Fake struct {
	// Paths maps a program name to the path LookPath returns for it.
	Paths map[string]string
	// Responses maps a command line to its response.
	Responses map[string]Response

	mu    sync.Mutex
	calls []process.Command
}

// LookPath returns the scripted path or exec.ErrNotFound.
func (f *Fake) LookPath(name string) (string, error) {
	if p, ok := f.Paths[name]; ok {
		return p, nil
	}
	return "", fmt.Errorf("%s: %w", name, exec.ErrNotFound)
}

// Run records the command and returns its scripted response.
func (f *Fake) Run(_ context.Context, c process.Command) (process.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()

	line := Line(c)
	r, ok := f.Responses[line]
	if !ok {
		return process.Result{}, fmt.Errorf("unexpected command: %q", line)
	}
	if r.Err != nil {
		return process.Result{}, r.Err
	}
	res := process.Result{ExitCode: r.ExitCode}
	if c.Stdout != nil {
		_, _ = c.Stdout.Write([]byte(r.Stdout))
	} else {
		res.Stdout = []byte(r.Stdout)
	}
	if c.Stderr != nil {
		_, _ = c.Stderr.Write([]byte(r.Stderr))
	} else {
		res.Stderr = []byte(r.Stderr)
	}
	return res, nil
}

// Calls returns the commands run so far.
func (f *Fake) Calls() []process.Command {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]process.Command(nil), f.calls...)
}

// Line renders a command as the key used in Responses.
func Line(c process.Command) string {
	return strings.Join(append([]string{c.Path}, c.Args...), " ")
}

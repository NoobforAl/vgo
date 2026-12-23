// Package process runs external programs behind an interface that tests replace.
package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/NoobforAl/vgo/internal/platform"
)

// Command describes a program to run. No shell is involved.
type Command struct {
	Path  string
	Args  []string
	Env   []string // extra "KEY=value" entries added to the current environment
	Dir   string
	Stdin io.Reader
	// Stdout and Stderr receive output as it arrives. When nil, output is
	// captured in the Result instead.
	Stdout io.Writer
	Stderr io.Writer
	// Shield keeps a Ctrl-C typed at the terminal from reaching the program,
	// so that vgo can let it finish. Cancelling the context still ends it. Do
	// not set it for a program that reads from the terminal.
	Shield bool
	// NoTerminal is Shield for a program that must not ask anything either: it
	// runs without the terminal vgo has, so its questions fail at once.
	NoTerminal bool
	// WaitDelay bounds how long Run waits for the output after the program has
	// ended or was killed, while something it started still holds it open. Zero
	// waits as long as it takes.
	WaitDelay time.Duration
	// Detach starts a program with its own window, such as a remote desktop
	// client, and does not wait for it: Run returns once it has started, and
	// cancelling the context later does not end it. Nothing of its input or
	// output is connected.
	Detach bool
}

// Result is the outcome of a program that ran.
type Result struct {
	ExitCode int
	Stdout   []byte
	Stderr   []byte
}

// Runner finds and runs programs.
type Runner interface {
	LookPath(name string) (string, error)
	// Run returns an error only when the program could not be run or the
	// context ended. A non-zero exit status is reported in the Result.
	Run(ctx context.Context, c Command) (Result, error)
}

// Exec is the Runner that starts real programs.
type Exec struct{}

// LookPath searches PATH.
func (Exec) LookPath(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("look up program: %w", err)
	}
	return path, nil
}

// Run starts the program and waits for it.
func (Exec) Run(ctx context.Context, c Command) (Result, error) {
	if c.Detach {
		return Result{}, detach(ctx, c)
	}
	cmd := exec.CommandContext(ctx, c.Path, c.Args...)
	cmd.Dir = c.Dir
	if len(c.Env) > 0 {
		cmd.Env = append(os.Environ(), c.Env...)
	}
	cmd.Stdin = c.Stdin
	switch {
	case c.NoTerminal:
		cmd.SysProcAttr = platform.WithoutTerminal()
	case c.Shield:
		cmd.SysProcAttr = platform.Shielded()
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = c.Stdout, c.Stderr
	if c.Stdout == nil {
		cmd.Stdout = &stdout
	}
	if c.Stderr == nil {
		cmd.Stderr = &stderr
	}

	cmd.WaitDelay = c.WaitDelay
	err := cmd.Run()
	res := Result{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	if ctx.Err() != nil {
		return res, fmt.Errorf("run %s: %w", c.Path, ctx.Err())
	}
	// The program ended well; only what it left behind held the output.
	if errors.Is(err, exec.ErrWaitDelay) {
		return res, nil
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		res.ExitCode = exit.ExitCode()
		return res, nil
	}
	if err != nil {
		return res, fmt.Errorf("run %s: %w", c.Path, err)
	}
	return res, nil
}

// detach starts the program and leaves it to run.
func detach(ctx context.Context, c Command) error {
	if ctx.Err() != nil {
		return fmt.Errorf("run %s: %w", c.Path, ctx.Err())
	}
	// The program outlives the command of vgo that started it.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), c.Path, c.Args...)
	cmd.Dir = c.Dir
	if len(c.Env) > 0 {
		cmd.Env = append(os.Environ(), c.Env...)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", c.Path, err)
	}
	if err := cmd.Process.Release(); err != nil {
		return fmt.Errorf("let go of %s: %w", c.Path, err)
	}
	return nil
}

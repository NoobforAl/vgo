// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package winrm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	winrmlib "github.com/masterzen/winrm"

	"github.com/NoobforAl/vgo/internal/core"
)

// inputChunk is how much standard input one message carries.
const inputChunk = 32 << 10

// execution is one command for a shell of the machine.
type execution struct {
	line           string    // as cmd.exe reads it
	stdin          io.Reader // nil: none
	stdout, stderr io.Writer // nil discards
	tries          int       // of opening the shell; 0: winrm.max_tries
	// sent, if set, is called once the machine has been asked to run the
	// command: from then on something may run there.
	sent func()
}

// Execute runs PowerShell in the machine and returns its exit status. With
// Sudo it runs elevated, as a scheduled task, which is what Vagrant's
// "privileged" does.
func (c *Communicator) Execute(ctx context.Context, command core.GuestCommand) (int, error) {
	ctx, cancel := withInterrupt(ctx)
	defer cancel()
	if command.Sudo {
		return c.elevated(ctx, command)
	}
	return c.script(ctx, wrap(command.Line), command.Stdout, command.Stderr)
}

// Cmd runs a line in the cmd shell of the machine and returns its exit status.
func (c *Communicator) Cmd(ctx context.Context, line string, stdout, stderr io.Writer) (int, error) {
	// The library puts the line into the message as CDATA.
	if strings.Contains(line, "]]>") {
		return -1, ErrCommandLine
	}
	ctx, cancel := withInterrupt(ctx)
	defer cancel()
	return c.run(ctx, execution{line: line, stdout: stdout, stderr: stderr})
}

// script runs a PowerShell script, on the command line when it fits.
func (c *Communicator) script(ctx context.Context, script string, stdout, stderr io.Writer) (int, error) {
	e := execution{line: encoded(script), stdout: stdout, stderr: stderr}
	if len(e.line) > maxCommandLine {
		e.line, e.stdin = encoded(bootstrap), strings.NewReader(scriptInput("", script))
	}
	return c.run(ctx, e)
}

// sink passes output on until it is told not to, or the writer fails. The
// library stops reading the machine when its output is not taken, so it never
// reports an error to it.
type sink struct {
	mu       sync.Mutex
	to       io.Writer
	err      error
	detached bool
}

func (s *sink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.to != nil && s.err == nil && !s.detached {
		_, s.err = s.to.Write(p)
	}
	return len(p), nil
}

func (s *sink) detach() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.detached = true
}

func (s *sink) failed() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// within runs work, which makes something in the machine and cannot be
// cancelled. When ctx ends, what work makes is taken back with undo, which is
// waited for no longer than grace.
func within[T any](ctx context.Context, grace time.Duration, work func() (T, error), undo func(T)) (T, error) {
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := work()
		done <- result{value, err}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
	}
	undone := make(chan struct{})
	go func() {
		defer close(undone)
		if r := <-done; r.err == nil {
			undo(r.value)
		}
	}()
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-undone:
	case <-timer.C:
	}
	var none T
	return none, stopped(ctx)
}

// briefly does clean-up work, and waits for it only a while.
func (c *Communicator) briefly(work func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		work()
	}()
	timer := time.NewTimer(c.grace)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

// open makes a shell in the machine. Nothing has run yet when it fails, so a
// machine that could not be reached is tried again.
func (c *Communicator) open(ctx context.Context, client *winrmlib.Client, tries int) (*winrmlib.Shell, error) {
	if tries == 0 {
		tries = max(c.cfg.MaxTries.V, 1)
	}
	for attempt := 1; ; attempt++ {
		shell, err := within(ctx, c.grace, client.CreateShell, func(s *winrmlib.Shell) { _ = s.Close() })
		if err == nil || attempt >= tries || !errors.Is(err, ErrConnect) {
			return shell, err //nolint:wrapcheck // the transport says what failed
		}
		if stop := sleep(ctx, c.retryDelay); stop != nil {
			return nil, stop
		}
	}
}

// run runs a command in a shell of its own.
func (c *Communicator) run(ctx context.Context, e execution) (int, error) {
	if err := stopped(ctx); err != nil {
		return -1, err
	}
	client, _, err := c.connection(ctx)
	if err != nil {
		return -1, err
	}
	shell, err := c.open(ctx, client, e.tries)
	if err != nil {
		return -1, err
	}
	// Closing fails when the machine is gone, and the shell with it.
	defer c.briefly(func() { _ = shell.Close() })

	if e.sent != nil {
		e.sent()
	}
	// The library is not given ctx: it would notice its end only between two
	// questions for output. The command is told to end below instead.
	command, err := within(ctx, c.grace, func() (*winrmlib.Command, error) { //nolint:contextcheck // see above
		return shell.ExecuteWithContext(context.Background(), e.line) //nolint:wrapcheck // said below
	}, func(command *winrmlib.Command) { _ = command.Close() })
	if err != nil {
		return -1, err
	}

	stdout, stderr := &sink{to: e.stdout}, &sink{to: e.stderr}
	done := make(chan struct{})
	go func() {
		defer close(done)
		var streams sync.WaitGroup
		streams.Go(func() { _, _ = io.Copy(stdout, command.Stdout) }) // ends with command.Error
		streams.Go(func() { _, _ = io.Copy(stderr, command.Stderr) })
		command.Wait()
		streams.Wait()
	}()

	unread := make(chan error, 1)
	if e.stdin == nil {
		unread <- nil
	} else {
		go func() { unread <- send(command.Stdin, e.stdin) }()
	}

	select {
	case <-done:
	case <-ctx.Done():
		stdout.detach()
		stderr.detach()
		c.briefly(func() {
			_ = command.Close() // ends the program in the machine
			<-done
		})
		return -1, stopped(ctx)
	}

	status := command.ExitCode()
	failed := command.Error() //nolint:wrapcheck // said below
	c.briefly(func() { _ = command.Close() })
	switch {
	case errors.Is(failed, ErrSilent), errors.Is(failed, ErrAuthentication):
		return -1, fmt.Errorf("run the command: %w", failed)
	case failed != nil:
		return -1, ErrDisconnected.Wrap(failed)
	}
	// The input is waited for: what could not be read from this computer is
	// the error. What the machine no longer took is not.
	select {
	case err := <-unread:
		if err != nil {
			return -1, err
		}
	case <-ctx.Done():
		return -1, stopped(ctx)
	}
	if err := errors.Join(stdout.failed(), stderr.failed()); err != nil {
		return -1, ErrTransfer.With("from", "the output of the command").With("to", "its writer").
			With("reason", err.Error()).Wrap(err)
	}
	return status, nil
}

// send gives the command its standard input and ends it. It returns the error
// of reading; a command that no longer takes input has ended, which its status
// tells.
func send(to io.WriteCloser, from io.Reader) error {
	buffer := make([]byte, inputChunk)
	for {
		n, err := io.ReadFull(from, buffer)
		if n > 0 {
			if _, writeErr := to.Write(buffer[:n]); writeErr != nil {
				return nil //nolint:nilerr // see above
			}
		}
		switch {
		case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
			_ = to.Close()
			return nil
		case err != nil:
			// Without its end the script does not take what arrived for all.
			_ = to.Close()
			return fmt.Errorf("read the input of the command: %w", err)
		}
	}
}

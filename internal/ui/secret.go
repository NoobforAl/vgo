// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/term"
)

// AskSecret implements UI.
func (c console) AskSecret(ctx context.Context, question string) ([]byte, error) {
	if !c.Interactive() {
		return nil, ErrNotInteractive
	}
	read := c.cfg.ReadSecret
	if read == nil {
		in, ok := c.cfg.In.(*os.File)
		if !ok {
			return nil, ErrNotInteractive
		}
		read = func(ctx context.Context) ([]byte, error) { return readSecret(ctx, in) }
	}
	c.ask.Lock()
	defer c.ask.Unlock()
	c.say(kindAsk, question)
	answer, err := read(ctx)
	// The line ending the user typed was not shown.
	c.write.Lock()
	defer c.write.Unlock()
	_, _ = io.WriteString(c.cfg.Out, "\n")
	return answer, err
}

// readSecret reads a line from a terminal that shows nothing of it. The terminal
// is as before when it returns, also when ctx ends first: the read cannot be
// stopped, so it is left behind for the end of the program.
func readSecret(ctx context.Context, in *os.File) ([]byte, error) {
	fd := int(in.Fd()) // #nosec G115 -- a descriptor is a small number
	before, err := term.GetState(fd)
	if err != nil {
		return nil, ErrNotInteractive.Wrap(err)
	}
	type result struct {
		answer []byte
		err    error
	}
	done := make(chan result, 1)
	go func() {
		answer, err := term.ReadPassword(fd)
		done <- result{answer, err}
	}()
	select {
	case r := <-done:
		if r.err != nil && !errors.Is(r.err, io.EOF) {
			return nil, fmt.Errorf("reading the answer: %w", r.err)
		}
		return r.answer, nil
	case <-ctx.Done():
		if err := term.Restore(fd, before); err != nil {
			return nil, fmt.Errorf("turn the echo of the terminal on again: %w", err)
		}
		return nil, fmt.Errorf("reading the answer: %w", context.Cause(ctx))
	}
}

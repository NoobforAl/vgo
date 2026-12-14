// Package push holds what the push strategies share. A push runs programs on
// this computer or sends its files away, so nothing here runs unless the user
// asked with "vgo push".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package push

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/ui"
)

// Env is what a strategy works with.
type Env struct {
	Root     string // the project directory; relative paths are taken from it
	UI       ui.UI  // scrubs secrets from everything said to it
	Runner   process.Runner
	Platform platform.Platform
	Stdin    io.Reader
}

// Path resolves a path of the configuration as Ruby's expand_path does from the
// project directory.
func (e Env) Path(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := e.Platform.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	switch {
	case filepath.IsAbs(path):
		return filepath.Clean(path)
	// On Windows "/x" is on the volume of the project.
	case strings.HasPrefix(path, "/") || strings.HasPrefix(path, string(filepath.Separator)):
		return filepath.Join(filepath.VolumeName(e.Root)+string(filepath.Separator), path)
	default:
		return filepath.Join(e.Root, path)
	}
}

// Stream runs a program and says what it prints, one line at a time, so that
// secrets in it are scrubbed.
func (e Env) Stream(ctx context.Context, c process.Command) (process.Result, error) {
	var mu sync.Mutex
	stdout := &lineWriter{mu: &mu, say: e.UI.Info}
	stderr := &lineWriter{mu: &mu, say: e.UI.Warn}
	c.Stdout, c.Stderr = stdout, stderr
	res, err := e.Runner.Run(ctx, c)
	stdout.flush()
	stderr.flush()
	return res, err //nolint:wrapcheck // the runner names the program
}

// lineWriter says what is written to it one line at a time.
type lineWriter struct {
	mu   *sync.Mutex
	say  func(string)
	held []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.held = append(w.held, p...)
	for {
		line, rest, found := bytes.Cut(w.held, []byte("\n"))
		if !found {
			return len(p), nil
		}
		w.say(strings.TrimRight(string(line), "\r"))
		w.held = rest
	}
}

func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.held) > 0 {
		w.say(strings.TrimRight(string(w.held), "\r"))
		w.held = nil
	}
}

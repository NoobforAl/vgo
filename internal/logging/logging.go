// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

// Package logging writes Vagrant's log lines through log/slog.
//
// A line is " INFO vagrant::cli: message", or with timestamps
// "2006-01-02 15:04:05 [ INFO] message". Attributes follow the message as
// key=value, and every line is scrubbed of secrets before it is written.
package logging

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/secrets"
)

// NameKey is the attribute that sets the logger name, as in
// log.With(logging.NameKey, "vagrant::cli"). Inside a group it is an ordinary
// attribute.
const NameKey = "logger"

// Levels that log/slog does not define.
const (
	LevelTrace = slog.Level(-8)
	LevelFatal = slog.Level(12)
)

const defaultName = "vagrant"

// CodeLogFile reports a log file that cannot be opened.
const CodeLogFile apperr.Code = "log_file_unavailable"

var errLogFile = apperr.New(CodeLogFile, "unable to open log file %{path}")

// Options configures Setup.
type Options struct {
	// Level is trace, debug, info, warn, error or fatal, in any case. Empty
	// turns logging off; an unknown level means fatal.
	Level string
	// File, when set, is appended to instead of writing to Stderr.
	File string
	// Timestamp selects the timestamp line format.
	Timestamp bool
	// Stderr is the default destination. Nil means os.Stderr.
	Stderr io.Writer
	// Scrubber masks secrets. Nil still masks URL credentials.
	Scrubber *secrets.Scrubber
	// Now is the clock for timestamps. Nil means time.Now.
	Now func() time.Time
}

// Setup returns a logger and the closer for its destination. The closer is
// never nil when the error is nil. A file that cannot be opened is reported as
// an *apperr.Error with code CodeLogFile.
func Setup(o Options) (*slog.Logger, io.Closer, error) {
	if o.Level == "" {
		return slog.New(slog.DiscardHandler), nopCloser{}, nil
	}

	w := o.Stderr
	if w == nil {
		w = os.Stderr
	}
	var closer io.Closer = nopCloser{}
	if o.File != "" {
		f, err := openFile(o.File)
		if err != nil {
			return nil, nil, errLogFile.With("path", o.File).Wrap(err)
		}
		w, closer = f, f
	}

	now := o.Now
	if now == nil {
		now = time.Now
	}
	return slog.New(&handler{
		out:       &output{w: w},
		level:     parseLevel(o.Level),
		name:      defaultName,
		timestamp: o.Timestamp,
		scrubber:  o.Scrubber,
		now:       now,
	}), closer, nil
}

// openFile opens path for appending, creating it and its parents as private.
func openFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}
	return f, nil
}

func parseLevel(s string) slog.Level {
	switch strings.ToLower(s) {
	case "trace":
		return LevelTrace
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return LevelFatal
	}
}

type nopCloser struct{}

func (nopCloser) Close() error { return nil }

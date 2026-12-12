// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/NoobforAl/vgo/internal/secrets"
)

// output is the destination shared by a handler and everything derived from it.
type output struct {
	mu sync.Mutex
	w  io.Writer
}

// field is a flattened attribute. It is scrubbed and quoted when written, so
// that secrets registered after With are still masked.
type field struct{ key, value string }

type handler struct {
	out       *output
	level     slog.Level
	name      string
	group     string // open groups as a key prefix, "a.b."
	fields    []field
	timestamp bool
	scrubber  *secrets.Scrubber
	now       func() time.Time
}

// Enabled reports whether level is logged.
func (h *handler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level
}

// WithAttrs returns a handler that adds attrs to every line.
func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	c := *h
	c.fields = slices.Clip(h.fields)
	for _, a := range attrs {
		c.add(h.group, a)
	}
	return &c
}

// WithGroup returns a handler that prefixes later attribute keys with name.
func (h *handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := *h
	c.group += name + "."
	return &c
}

// add records one attribute on h, which must be a private copy.
func (h *handler) add(prefix string, a slog.Attr) {
	v := a.Value.Resolve()
	if a.Key == "" && v.Kind() == slog.KindAny && v.Any() == nil {
		return
	}
	if v.Kind() == slog.KindGroup {
		if a.Key != "" {
			prefix += a.Key + "."
		}
		for _, member := range v.Group() {
			h.add(prefix, member)
		}
		return
	}
	if prefix == "" && a.Key == NameKey {
		if name := v.String(); name != "" {
			h.name = name
		}
		return
	}
	h.fields = append(h.fields, field{prefix + a.Key, valueString(v)})
}

// Handle writes one record with a single Write call.
func (h *handler) Handle(_ context.Context, r slog.Record) error {
	c := *h
	c.fields = slices.Clip(h.fields)
	r.Attrs(func(a slog.Attr) bool {
		c.add(h.group, a)
		return true
	})

	// Secrets are masked before newlines are rewritten and values are quoted,
	// either of which would stop a secret from matching.
	var b strings.Builder
	if c.timestamp {
		fmt.Fprintf(&b, "%s [%5s] ", c.now().Format(time.DateTime), levelName(r.Level))
	} else {
		fmt.Fprintf(&b, "%5s %s: ", levelName(r.Level), c.name)
	}
	b.WriteString(strings.TrimRight(c.scrubber.Scrub(r.Message), "\r\n"))
	for _, f := range c.fields {
		b.WriteByte(' ')
		b.WriteString(quote(c.scrubber.Scrub(f.key)))
		b.WriteByte('=')
		b.WriteString(quote(c.scrubber.Scrub(f.value)))
	}

	line := newlines.Replace(c.scrubber.Scrub(b.String())) + "\n"

	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	if _, err := io.WriteString(c.out.w, line); err != nil {
		return fmt.Errorf("write log: %w", err)
	}
	return nil
}

// newlines keeps the line breaks of a message and drops carriage returns, which
// would otherwise overwrite text on a terminal.
var newlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func levelName(l slog.Level) string {
	switch {
	case l < slog.LevelDebug:
		return "TRACE"
	case l < slog.LevelInfo:
		return "DEBUG"
	case l < slog.LevelWarn:
		return "INFO"
	case l < slog.LevelError:
		return "WARN"
	case l < LevelFatal:
		return "ERROR"
	default:
		return "FATAL"
	}
}

func valueString(v slog.Value) string {
	if v.Kind() == slog.KindAny {
		if b, ok := v.Any().([]byte); ok {
			return string(b)
		}
	}
	return v.String()
}

// quote returns s as is, or quoted when it would be ambiguous in key=value.
func quote(s string) string {
	ambiguous := func(r rune) bool {
		return r == ' ' || r == '"' || r == '=' || !unicode.IsPrint(r)
	}
	if s == "" || !utf8.ValidString(s) || strings.ContainsFunc(s, ambiguous) {
		return strconv.Quote(s)
	}
	return s
}

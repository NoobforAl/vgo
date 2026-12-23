// Package uitest records what code says, for tests.
package uitest

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/ui"
)

// Message is one call on the UI.
type Message struct {
	Target string
	Kind   string // "output", "info", "success", "warn", "error", "detail", "ask" or "machine"
	Text   string // for machine records: the type and data joined by ","
}

// Recorder is a ui.UI that stores messages. Answers are returned by Ask in
// order; when none are left, Ask fails.
type Recorder struct {
	Answers []string

	mu   sync.Mutex
	msgs []Message
}

func (r *Recorder) add(target, kind, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, Message{Target: target, Kind: kind, Text: text})
}

// Messages returns what was recorded.
func (r *Recorder) Messages() []Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Message(nil), r.msgs...)
}

// Text returns the text of every message of the given kinds, one per line. With
// no kinds it returns all messages except machine records.
func (r *Recorder) Text(kinds ...string) string {
	var out []string
	for _, m := range r.Messages() {
		if len(kinds) == 0 && m.Kind != "machine" {
			out = append(out, m.Text)
		}
		for _, k := range kinds {
			if m.Kind == k {
				out = append(out, m.Text)
			}
		}
	}
	return strings.Join(out, "\n")
}

func (r *Recorder) ask(target, q string) (string, error) {
	r.add(target, "ask", q)
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.Answers) == 0 {
		return "", errors.New("uitest: no answer scripted")
	}
	a := r.Answers[0]
	r.Answers = r.Answers[1:]
	return a, nil
}

var _ ui.UI = (*Recorder)(nil)

// Output records an "output" message.
func (r *Recorder) Output(m string) { r.add("", "output", m) }

// Info records an "info" message.
func (r *Recorder) Info(m string) { r.add("", "info", m) }

// Success records a "success" message.
func (r *Recorder) Success(m string) { r.add("", "success", m) }

// Warn records a "warn" message.
func (r *Recorder) Warn(m string) { r.add("", "warn", m) }

// Error records an "error" message.
func (r *Recorder) Error(m string) { r.add("", "error", m) }

// Detail records a "detail" message.
func (r *Recorder) Detail(m string) { r.add("", "detail", m) }

// Ask records the question and returns the next scripted answer.
func (r *Recorder) Ask(q string) (string, error) { return r.ask("", q) }

// AskSecret records the question and returns the next scripted answer.
func (r *Recorder) AskSecret(_ context.Context, q string) ([]byte, error) { return r.askSecret("", q) }

func (r *Recorder) askSecret(target, q string) ([]byte, error) {
	answer, err := r.ask(target, q)
	return []byte(answer), err
}

// Machine records a machine-readable record.
func (r *Recorder) Machine(kind string, data ...string) {
	r.add("", "machine", strings.Join(append([]string{kind}, data...), ","))
}

// Prefixed returns a UI that records messages under target.
func (r *Recorder) Prefixed(target string) ui.UI { return prefixed{r, target} }

// Interactive always reports true.
func (r *Recorder) Interactive() bool { return true }

type prefixed struct {
	r      *Recorder
	target string
}

func (p prefixed) Output(m string)  { p.r.add(p.target, "output", m) }
func (p prefixed) Info(m string)    { p.r.add(p.target, "info", m) }
func (p prefixed) Success(m string) { p.r.add(p.target, "success", m) }
func (p prefixed) Warn(m string)    { p.r.add(p.target, "warn", m) }
func (p prefixed) Error(m string)   { p.r.add(p.target, "error", m) }
func (p prefixed) Detail(m string)  { p.r.add(p.target, "detail", m) }

func (p prefixed) Ask(q string) (string, error) { return p.r.ask(p.target, q) }

func (p prefixed) AskSecret(_ context.Context, q string) ([]byte, error) {
	return p.r.askSecret(p.target, q)
}

func (p prefixed) Machine(kind string, data ...string) {
	p.r.add(p.target, "machine", strings.Join(append([]string{kind}, data...), ","))
}

func (p prefixed) Prefixed(target string) ui.UI { return prefixed{p.r, target} }

func (p prefixed) Interactive() bool { return true }

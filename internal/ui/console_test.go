// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package ui

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/NoobforAl/vgo/internal/secrets"
)

func newTest(mode Mode, input string) (UI, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	s := &secrets.Scrubber{}
	s.Add("hunter2")
	s.Add("a,b\nc")
	u := New(mode, Config{
		In:       strings.NewReader(input),
		Out:      &out,
		Err:      &errOut,
		InTTY:    true,
		Scrubber: s,
		Now:      func() time.Time { return time.Unix(1700000000, 999) },
	})
	return u, &out, &errOut
}

func TestSelectMode(t *testing.T) {
	// A terminal that supports color.
	tty := Selection{ColorSupported: true, StdoutTTY: true}
	with := func(change func(*Selection)) Selection {
		s := tty
		change(&s)
		return s
	}
	tests := []struct {
		name string
		in   Selection
		want Mode
	}{
		{"default", tty, Colored},
		{"no color", with(func(s *Selection) { s.NoColor = true }), Basic},
		{"unsupported terminal", with(func(s *Selection) { s.ColorSupported = false }), Basic},
		{"not a tty", with(func(s *Selection) { s.StdoutTTY = false }), Basic},
		{"forced color beats no color", Selection{NoColor: true, Color: true}, Colored},
		{"machine-readable beats color", Selection{Color: true, MachineReadable: true}, MachineReadable},
		{"no-tty beats everything", Selection{Color: true, MachineReadable: true, NoTTY: true}, NonInteractive},
	}
	for _, tt := range tests {
		if got := SelectMode(tt.in); got != tt.want {
			t.Errorf("%s: SelectMode(%+v) = %d, want %d", tt.name, tt.in, got, tt.want)
		}
	}
}

func TestMessages(t *testing.T) {
	tests := []struct {
		name    string
		mode    Mode
		do      func(UI)
		out     string
		errText string
	}{
		{"basic kinds", Basic, func(u UI) {
			u.Output("a")
			u.Info("b")
			u.Success("c")
			u.Warn("d")
			u.Detail("e")
			u.Error("f")
		}, "a\nb\nc\nd\ne\n", "f\n"},
		{"basic keeps one trailing newline", Basic, func(u UI) { u.Output("a\n") }, "a\n", ""},
		{"basic empty", Basic, func(u UI) { u.Output("") }, "\n", ""},
		{"non-interactive is plain", NonInteractive, func(u UI) {
			u.Prefixed("web").Success("up")
			u.Error("no")
		}, "==> web: up\n", "no\n"},
		{"prefixed", Basic, func(u UI) {
			p := u.Prefixed("web")
			p.Output("a\nb")
			p.Detail("c\n\nd")
			p.Error("e")
		}, "==> web: a\n==> web: b\n    web: c\n    web: \n    web: d\n", "==> web: e\n"},
		{"prefixed trailing newline", Basic, func(u UI) { u.Prefixed("web").Info("a\n") },
			"==> web: a\n==> web: \n", ""},
		{"prefixed empty", Basic, func(u UI) { u.Prefixed("web").Detail("") }, "    web: \n", ""},
		{"empty target", Basic, func(u UI) { u.Prefixed("").Output("a") }, "==>  a\n", ""},
		{"prefixed again", Basic, func(u UI) { u.Prefixed("web").Prefixed("db").Output("a") },
			"==> db: a\n", ""},
		{"colored", Colored, func(u UI) {
			u.Output("a")
			u.Info("b")
			u.Detail("c")
			u.Success("d")
			u.Warn("e")
			u.Error("f")
		}, "\x1b[0ma\x1b[0m\n\x1b[0mb\x1b[0m\n\x1b[0mc\x1b[0m\n\x1b[0;32md\x1b[0m\n\x1b[0;33me\x1b[0m\n",
			"\x1b[0;31mf\x1b[0m\n"},
		{"colored prefixed", Colored, func(u UI) {
			p := u.Prefixed("web")
			p.Output("a\nb")
			p.Detail("c")
			p.Success("d")
			p.Error("e")
		}, "\x1b[1m==> web: a\n==> web: b\x1b[0m\n\x1b[0m    web: c\x1b[0m\n\x1b[1;32m==> web: d\x1b[0m\n",
			"\x1b[1;31m==> web: e\x1b[0m\n"},
		{"machine record is silent elsewhere", Basic, func(u UI) { u.Machine("state", "running") }, "", ""},
		{"machine-readable ui records", MachineReadable, func(u UI) {
			u.Output("a")
			u.Info("b")
			u.Success("c")
			u.Warn("d")
			u.Error("e")
			u.Detail("f")
		}, "1700000000,,ui,output,a\n1700000000,,ui,info,b\n1700000000,,ui,success,c\n" +
			"1700000000,,ui,warn,d\n1700000000,,ui,error,e\n1700000000,,ui,detail,f\n", ""},
		{"machine-readable escaping", MachineReadable, func(u UI) {
			u.Machine("type", "a,b", "c\nd\r")
			u.Machine("empty")
		}, "1700000000,,type,a%!(VAGRANT_COMMA)b,c\\nd\\r\n1700000000,,empty,\n", ""},
		{"machine-readable prefixed", MachineReadable, func(u UI) {
			p := u.Prefixed("web")
			p.Machine("state", "running")
			p.Info("a,\nb")
			p.Detail("c")
		}, "1700000000,web,state,running\n" +
			"1700000000,web,ui,info,==> web: a%!(VAGRANT_COMMA)\\n==> web: b\n" +
			"1700000000,web,ui,detail,    web: c\n", ""},
		{"secrets", Basic, func(u UI) {
			u.Output("pw hunter2")
			u.Prefixed("web").Error("https://bob:x@host a,b\nc")
		}, "pw *****\n", "==> web: https://*****@host *****\n"},
		{"secrets in color", Colored, func(u UI) { u.Warn("hunter2") }, "\x1b[0;33m*****\x1b[0m\n", ""},
		{"secrets in records", MachineReadable, func(u UI) {
			u.Machine("hunter2", "a,b\nc", "x hunter2")
			u.Prefixed("hunter2").Output("hunter2")
		}, "1700000000,,*****,*****,x *****\n1700000000,*****,ui,output,==> *****: *****\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u, out, errOut := newTest(tt.mode, "")
			tt.do(u)
			if got := out.String(); got != tt.out {
				t.Errorf("stdout = %q, want %q", got, tt.out)
			}
			if got := errOut.String(); got != tt.errText {
				t.Errorf("stderr = %q, want %q", got, tt.errText)
			}
		})
	}
}

func TestAsk(t *testing.T) {
	tests := []struct {
		name     string
		mode     Mode
		target   string
		input    string
		answer   string
		rest     string
		out      string
		wantFail bool
	}{
		{"basic", Basic, "", "yes\nmore\n", "yes", "more\n", "ok? ", false},
		{"crlf", Basic, "", "yes\r\n", "yes", "", "ok? ", false},
		{"end of input", Basic, "", "y", "y", "", "ok? ", false},
		{"no input", Basic, "", "", "", "", "ok? ", false},
		{"prefixed", Basic, "web", "n\n", "n", "", "    web: ok? ", false},
		{"colored", Colored, "", "n\n", "n", "", "\x1b[0mok? \x1b[0m", false},
		{"colored prefixed", Colored, "web", "n\n", "n", "", "\x1b[0m    web: ok? \x1b[0m", false},
		{"machine-readable", MachineReadable, "", "y\n", "", "y\n", "", true},
		{"non-interactive", NonInteractive, "web", "y\n", "", "y\n", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := strings.NewReader(tt.input)
			var out bytes.Buffer
			u := New(tt.mode, Config{In: in, Out: &out, Err: io.Discard, InTTY: true})
			if tt.target != "" {
				u = u.Prefixed(tt.target)
			}
			if got := u.Interactive(); got == tt.wantFail {
				t.Errorf("Interactive() = %v", got)
			}
			answer, err := u.Ask("ok? ")
			if errors.Is(err, ErrNotInteractive) != tt.wantFail || (err != nil) != tt.wantFail {
				t.Errorf("err = %v", err)
			}
			if answer != tt.answer {
				t.Errorf("answer = %q, want %q", answer, tt.answer)
			}
			if got := out.String(); got != tt.out {
				t.Errorf("stdout = %q, want %q", got, tt.out)
			}
			if rest, _ := io.ReadAll(in); string(rest) != tt.rest {
				t.Errorf("unread = %q, want %q", rest, tt.rest)
			}
		})
	}
}

func TestAskWithoutTTY(t *testing.T) {
	for _, mode := range []Mode{Colored, Basic} {
		var out bytes.Buffer
		u := New(mode, Config{In: strings.NewReader("y\n"), Out: &out})
		if _, err := u.Ask("ok?"); !errors.Is(err, ErrNotInteractive) || u.Interactive() {
			t.Errorf("mode %d: err = %v", mode, err)
		}
		if out.Len() != 0 {
			t.Errorf("mode %d: wrote %q", mode, out.String())
		}
	}
}

func TestAskReadError(t *testing.T) {
	broken := errors.New("broken")
	u := New(Basic, Config{In: iotest.ErrReader(broken), Out: io.Discard, InTTY: true})
	if _, err := u.Ask("ok?"); !errors.Is(err, broken) {
		t.Errorf("err = %v", err)
	}
}

type pipeWriter struct{}

func (pipeWriter) Write([]byte) (int, error) { return 0, syscall.EPIPE }

func TestBrokenPipeIgnored(t *testing.T) {
	for _, mode := range []Mode{Colored, Basic, MachineReadable, NonInteractive} {
		u := New(mode, Config{In: strings.NewReader("y\n"), Out: pipeWriter{}, Err: pipeWriter{}, InTTY: true})
		u.Output("a")
		u.Error("b")
		u.Machine("c")
		if u.Interactive() {
			if answer, err := u.Ask("d"); answer != "y" || err != nil {
				t.Errorf("mode %d: Ask = %q, %v", mode, answer, err)
			}
		}
	}
}

// The writer is not safe for concurrent use: this relies on the UI's lock, and
// the race detector checks it.
func TestConcurrentUse(t *testing.T) {
	const n = 50
	u, out, _ := newTest(Basic, "")
	var wg sync.WaitGroup
	for range n {
		for _, target := range []string{"web", "db"} {
			wg.Go(func() { u.Prefixed(target).Info("a\nb") })
		}
		wg.Go(func() { u.Output("c") })
	}
	wg.Wait()

	got := out.String()
	for _, block := range []string{"==> web: a\n==> web: b\n", "==> db: a\n==> db: b\n", "c\n"} {
		if c := strings.Count(got, block); c != n {
			t.Errorf("%q appears %d times, want %d", block, c, n)
		}
		got = strings.ReplaceAll(got, block, "")
	}
	if got != "" {
		t.Errorf("unexpected output %q", got)
	}
}

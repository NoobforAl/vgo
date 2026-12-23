// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/secrets"
)

// ErrNotInteractive is returned by Ask when no question can be asked.
var ErrNotInteractive = apperr.New("ui_expects_tty",
	"vgo is attempting to interface with the UI in a way that requires\n"+
		"a TTY. Most actions in vgo that require a TTY have configuration\n"+
		"switches to disable this requirement. Please do that or run vgo\n"+
		"with TTY.").WithClass("Vagrant::Errors::UIExpectsTTY")

// Config is what a UI reads from and writes to.
type Config struct {
	In       io.Reader // nil means os.Stdin
	Out, Err io.Writer // nil means os.Stdout and os.Stderr
	InTTY    bool      // whether In is a terminal
	// ReadSecret reads a password. Nil reads it from In, a terminal, and turns
	// its echo off meanwhile.
	ReadSecret func(ctx context.Context) ([]byte, error)
	Scrubber   *secrets.Scrubber
	Now        func() time.Time // nil means time.Now
}

// The message kinds, as named in machine-readable "ui" records.
const (
	kindOutput  = "output"
	kindInfo    = "info"
	kindSuccess = "success"
	kindWarn    = "warn"
	kindError   = "error"
	kindDetail  = "detail"
	kindAsk     = "ask"
)

// machineEscaper keeps a value from breaking the record format. The comma
// token is the one Vagrant's consumers already parse.
var machineEscaper = strings.NewReplacer(",", "%!(VAGRANT_COMMA)", "\n", `\n`, "\r", `\r`)

// catchBrokenPipe stops SIGPIPE from killing the process when standard output
// or error is closed; the write fails instead and is ignored. The signal is
// caught rather than ignored so that child processes keep the default.
var catchBrokenPipe = sync.OnceFunc(func() {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
})

// shared is the state common to a UI and its Prefixed children.
type shared struct {
	mode  Mode
	cfg   Config
	write sync.Mutex // one message at a time
	ask   sync.Mutex // one question at a time
}

type console struct {
	*shared
	prefixed bool
	target   string
}

// New returns a UI that behaves according to mode.
func New(mode Mode, cfg Config) UI {
	if cfg.In == nil {
		cfg.In = os.Stdin
	}
	if cfg.Out == nil {
		cfg.Out = os.Stdout
	}
	if cfg.Err == nil {
		cfg.Err = os.Stderr
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	catchBrokenPipe()
	return console{shared: &shared{mode: mode, cfg: cfg}}
}

func (c console) Output(msg string)  { c.say(kindOutput, msg) }
func (c console) Info(msg string)    { c.say(kindInfo, msg) }
func (c console) Success(msg string) { c.say(kindSuccess, msg) }
func (c console) Warn(msg string)    { c.say(kindWarn, msg) }
func (c console) Error(msg string)   { c.say(kindError, msg) }
func (c console) Detail(msg string)  { c.say(kindDetail, msg) }

func (c console) Ask(question string) (string, error) {
	if !c.Interactive() {
		return "", ErrNotInteractive
	}
	c.ask.Lock()
	defer c.ask.Unlock()
	c.say(kindAsk, question)
	return readLine(c.cfg.In)
}

func (c console) Machine(kind string, data ...string) {
	if c.mode == MachineReadable {
		c.record(kind, data...)
	}
}

// Prefixed returns a UI for target. On an already prefixed UI the new target
// replaces the old one.
func (c console) Prefixed(target string) UI {
	return console{shared: c.shared, prefixed: true, target: target}
}

func (c console) Interactive() bool {
	return c.cfg.InTTY && (c.mode == Colored || c.mode == Basic)
}

// say scrubs, prefixes and writes one message.
func (c console) say(kind, msg string) {
	text := c.cfg.Scrubber.Scrub(msg)
	if c.prefixed {
		text = c.prefix(kind, text)
	}

	switch c.mode {
	case MachineReadable:
		c.record("ui", kind, text)
		return
	case Colored:
		text = c.colorize(kind, text)
	}

	// A question leaves the cursor on its line.
	if kind != kindAsk && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}

	w := c.cfg.Out
	if kind == kindError {
		w = c.cfg.Err
	}
	c.write.Lock()
	defer c.write.Unlock()
	// There is nowhere to report a failed write, such as a broken pipe.
	_, _ = io.WriteString(w, text)
}

// prefix marks every line of text as belonging to the target.
func (c console) prefix(kind, text string) string {
	marker := "==> "
	if kind == kindDetail || kind == kindAsk {
		marker = "    "
	}
	target := c.cfg.Scrubber.Scrub(c.target)
	if target != "" {
		target += ":"
	}
	start := marker + target + " "
	return start + strings.ReplaceAll(text, "\n", "\n"+start)
}

// colorize wraps text in one color sequence. Messages for a target are bold,
// except details and questions.
func (c console) colorize(kind, text string) string {
	style := "0"
	if c.prefixed && kind != kindDetail && kind != kindAsk {
		style = "1"
	}
	switch kind {
	case kindError:
		style += ";31"
	case kindSuccess:
		style += ";32"
	case kindWarn:
		style += ";33"
	}
	return "\x1b[" + style + "m" + text + "\x1b[0m"
}

// record writes "timestamp,target,kind,data...".
func (c console) record(kind string, data ...string) {
	scrub := c.cfg.Scrubber.Scrub
	fields := make([]string, len(data))
	for i, d := range data {
		fields[i] = machineEscaper.Replace(scrub(d))
	}
	// Vagrant leaves the target and kind as they are, but a machine name may
	// hold a comma or a line break too.
	rest := machineEscaper.Replace(scrub(c.target)) + "," + machineEscaper.Replace(scrub(kind)) +
		"," + strings.Join(fields, ",")

	c.write.Lock()
	defer c.write.Unlock()
	_, _ = fmt.Fprintf(c.cfg.Out, "%d,%s\n", c.cfg.Now().Unix(), rest)
}

// readLine reads up to a newline, one byte at a time so that nothing after it
// is taken from r. The end of input ends the line.
func readLine(r io.Reader) (string, error) {
	var line []byte
	var b [1]byte
	for {
		n, err := r.Read(b[:])
		if n > 0 {
			if b[0] == '\n' {
				break
			}
			line = append(line, b[0])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("reading the answer: %w", err)
		}
	}
	return strings.TrimSuffix(string(line), "\r"), nil
}

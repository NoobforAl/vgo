// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package ssh

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"

	"github.com/NoobforAl/vgo/internal/core"
)

// The markers that separate the output of a command from what the login shell
// prints. The script names them in two halves, so that an echoed script does not
// contain them.
const (
	markHead  = "41e57d38-b4f7-4e46-9c38-"
	beginTail = "13873d338b86-vgo-begin"
	endTail   = "13873d338b86-vgo-end"
)

func printMark(tail string) string { return "printf '%s%s' '" + markHead + "' '" + tail + "'" }

// Execute runs a command in config.ssh.shell, with config.ssh.sudo_command if it
// asks for the superuser, and returns its exit status.
func (c *Communicator) Execute(ctx context.Context, command core.GuestCommand) (int, error) {
	conn, err := c.client(ctx)
	if err != nil {
		return -1, err
	}
	result, err := c.run(ctx, conn, command)
	if err != nil {
		return -1, err
	}
	return result.status, nil
}

type runResult struct {
	status  int
	started bool // the shell read the script
}

// environment makes a line of the script that exports a variable.
func (c *Communicator) environment(name, value string) string {
	line := strings.Replace(c.cfg.ExportCommandTemplate.V, "%ENV_KEY%", name, 1)
	return strings.Replace(line, "%ENV_VALUE%", value, 1) + "\n"
}

// shell is the program the script is given to.
func (c *Communicator) shell(sudo bool) string {
	if sudo {
		return strings.ReplaceAll(c.cfg.SudoCommand.V, "%c", c.cfg.Shell.V)
	}
	return c.cfg.Shell.V
}

// agentSocket asks where the forwarded agent listens, to tell the superuser too:
// some boxes do not keep SSH_AUTH_SOCK in sudo.
func (c *Communicator) agentSocket(ctx context.Context, conn *connection) (string, error) {
	var out bytes.Buffer
	if _, err := c.run(ctx, conn, core.GuestCommand{Line: `echo; printf "$SSH_AUTH_SOCK"`, Stdout: &out}); err != nil {
		return "", err
	}
	lines := strings.Split(out.String(), "\n")
	return strings.TrimSpace(lines[len(lines)-1]), nil
}

func (c *Communicator) run(ctx context.Context, conn *connection, command core.GuestCommand) (_ runResult, err error) {
	answered := untilAnswered(ctx, conn)
	defer func() { err = answered(err) }()

	var socket string
	if command.Sudo && conn.forwardAgent {
		if socket, err = c.agentSocket(ctx, conn); err != nil {
			return runResult{}, err
		}
		if socket == "" {
			c.warnOnce("config.ssh.forward_agent is set, but the machine has no SSH_AUTH_SOCK.")
		}
	}

	s, err := conn.openSession()
	if err != nil {
		return runResult{}, err
	}
	defer func() { _ = s.channel.Close() }()

	var ok bool
	for _, name := range c.cfg.ForwardEnv.V {
		value, set := c.lookupEnv(name)
		if !set {
			continue
		}
		ok, err = s.request("env", envRequest{Name: name, Value: value})
		if err != nil {
			return runResult{}, err
		}
		if !ok {
			c.warnOnce("The machine refused the variable " + name +
				" of config.ssh.forward_env; its SSH server must accept it (AcceptEnv).")
		}
	}
	if conn.forwardAgent {
		ok, err = s.request("auth-agent-req@openssh.com", nil)
		if err != nil {
			return runResult{}, err
		}
		if !ok {
			c.warnOnce("The machine refused to forward the SSH agent.")
		}
	}

	pty := c.cfg.PTY.V
	if pty {
		ok, err = s.request("pty-req", ptyRequest{Term: "vt100", Columns: 80, Rows: 24, Width: 640, Height: 480, Modes: "\x00"})
		if err != nil {
			return runResult{}, err
		}
		if !ok {
			return runResult{}, ErrChannel.With("what", "the terminal that config.ssh.pty asks for")
		}
	}
	ok, err = s.request("exec", execRequest{Command: c.shell(command.Sudo)})
	if err != nil {
		return runResult{}, err
	}
	if !ok {
		return runResult{}, ErrChannel.With("what", "to run the shell")
	}

	var script strings.Builder
	if pty {
		script.WriteString("stty raw -echo\n")
		for _, name := range []string{"PS1", "PS2", "PROMPT_COMMAND"} {
			script.WriteString(c.environment(name, ""))
		}
	}
	script.WriteString(c.environment("TERM", "vt100"))
	if socket != "" {
		script.WriteString(c.environment("SSH_AUTH_SOCK", socket))
	}
	script.WriteString(printMark(beginTail) + "\n")
	if !pty {
		script.WriteString("(>&2 " + printMark(beginTail) + ")\n")
	}
	script.WriteString(command.Line + "\n")
	if pty {
		script.WriteString("exitcode=$?\n" + printMark(endTail) + "\nexit $exitcode\n")
	} else {
		script.WriteString("exit\n")
	}

	stdout := &markedWriter{out: orDiscard(command.Stdout), begin: markHead + beginTail}
	stderr := &markedWriter{out: orDiscard(command.Stderr), begin: markHead + beginTail}
	if pty {
		stdout.end = markHead + endTail
		stderr.begin = "" // a terminal has one stream; this one stays empty
	}
	_ = answered(nil) // wait watches ctx itself
	ended, err := c.wait(ctx, conn, s, strings.NewReader(script.String()), stdout, stderr)
	// What came before a marker that never showed explains why.
	stdout.flush()
	stderr.flush()
	if err != nil {
		return runResult{}, err
	}
	if failed := errors.Join(stdout.err, stderr.err); failed != nil {
		return runResult{}, ErrTransfer.With("from", "the output of the command").With("to", "its writer").
			With("reason", failed.Error()).Wrap(failed)
	}
	if pty && stdout.found && !stdout.ended {
		// The command ended the shell, so the end of its output is unknown.
		return runResult{}, ErrInvalidShell
	}
	return runResult{status: ended.status, started: stdout.found}, nil
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// preambleLimit bounds what is kept of the output before the marker.
const preambleLimit = 4096

// markedWriter passes on what comes after the begin marker, and before the end
// marker if there is one. With no begin marker it passes everything on. It
// remembers the first error of out and takes the rest without writing it, so
// that the channel keeps being read.
type markedWriter struct {
	out        io.Writer
	begin, end string

	found, ended bool
	held         []byte // not yet known to be output
	preamble     []byte
	err          error
}

func (m *markedWriter) emit(p []byte) {
	if len(p) == 0 || m.err != nil {
		return
	}
	_, m.err = m.out.Write(p)
}

func (m *markedWriter) Write(p []byte) (int, error) {
	n := len(p)
	if m.ended {
		return n, nil
	}
	if !m.found {
		if m.begin == "" {
			m.emit(p)
			return n, nil
		}
		m.held = append(m.held, p...)
		at := bytes.Index(m.held, []byte(m.begin))
		if at < 0 {
			if drop := len(m.held) - len(m.begin) + 1; drop > 0 {
				if room := preambleLimit - len(m.preamble); room > 0 {
					m.preamble = append(m.preamble, m.held[:min(drop, room)]...)
				}
				m.held = append(m.held[:0], m.held[drop:]...)
			}
			return n, nil
		}
		m.found = true
		p = append([]byte(nil), m.held[at+len(m.begin):]...)
		m.held, m.preamble = nil, nil
	}
	if m.end == "" {
		m.emit(p)
		return n, nil
	}
	m.held = append(m.held, p...)
	if at := bytes.Index(m.held, []byte(m.end)); at >= 0 {
		m.emit(m.held[:at])
		m.ended, m.held = true, nil
		return n, nil
	}
	if pass := len(m.held) - len(m.end) + 1; pass > 0 {
		m.emit(m.held[:pass])
		m.held = append(m.held[:0], m.held[pass:]...)
	}
	return n, nil
}

// flush writes what was held back when the expected marker did not come.
func (m *markedWriter) flush() {
	switch {
	case !m.found && m.begin != "":
		m.emit(append(m.preamble, m.held...))
	case !m.ended:
		m.emit(m.held)
	}
	m.held, m.preamble = nil, nil
}

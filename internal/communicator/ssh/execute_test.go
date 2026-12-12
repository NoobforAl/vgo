package ssh

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

// run executes a line and returns what it wrote.
func run(t *testing.T, c *Communicator, command core.GuestCommand) (status int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	command.Stdout, command.Stderr = &out, &errOut
	status, err := c.Execute(limited(t), command)
	if err != nil {
		t.Fatalf("Execute(%q): %v (stdout %q, stderr %q)", command.Line, err, out.String(), errOut.String())
	}
	return status, out.String(), errOut.String()
}

func TestExecute(t *testing.T) {
	s, _, c := connected(t, nil)

	status, out, errOut := run(t, c, core.GuestCommand{Line: "echo to-out; echo to-err >&2"})
	if status != 0 || out != "to-out\n" || errOut != "to-err\n" {
		t.Errorf("status %d, out %q, err %q", status, out, errOut)
	}
	// The noise the profile prints is left out, and the status is the last one.
	status, out, _ = run(t, c, core.GuestCommand{Line: "echo $TERM\nfalse"})
	if status != 1 || out != "vt100\n" {
		t.Errorf("status %d, out %q", status, out)
	}
	if status, _, _ = run(t, c, core.GuestCommand{Line: "exit 7"}); status != 7 {
		t.Errorf("exit 7 gave %d", status)
	}
	if status, out, _ = run(t, c, core.GuestCommand{Line: `echo "sudo=$VGO_SUDO"`}); status != 0 || out != "sudo=\n" {
		t.Errorf("without sudo: %d %q", status, out)
	}
	if status, out, _ = run(t, c, core.GuestCommand{Line: `echo "sudo=$VGO_SUDO"`, Sudo: true}); status != 0 || out != "sudo=1\n" {
		t.Errorf("with sudo: %d %q", status, out)
	}
	execs := s.seen(&s.execs)
	if !slices.Contains(execs, "bash -l") || !slices.Contains(execs, "sudo -E -H bash -l") {
		t.Errorf("shells asked for: %q", execs)
	}
	// Without writers, output is dropped.
	if status, err := c.Execute(limited(t), core.GuestCommand{Line: "echo ignored"}); err != nil || status != 0 {
		t.Errorf("%d %v", status, err)
	}
	// One connection served them all.
	if got := s.seen(&s.users); len(got) != 1 || got[0] != "vagrant" {
		t.Errorf("logins %q", got)
	}
}

func TestExecuteLargeOutput(t *testing.T) {
	_, _, c := connected(t, nil)
	status, out, _ := run(t, c, core.GuestCommand{Line: "yes abcdefgh | head -n 100000"})
	if status != 0 || out != strings.Repeat("abcdefgh\n", 100000) {
		t.Errorf("status %d, %d bytes", status, len(out))
	}
}

func TestShellSudoCommandAndExportTemplate(t *testing.T) {
	s, _, c := connected(t, func(cfg *config.SSH) {
		cfg.Shell.V = "sh"
		cfg.SudoCommand.V = "env VGO_SUDO=other %c"
		cfg.ExportCommandTemplate.V = `export %ENV_KEY%="pre-%ENV_VALUE%"`
		cfg.Username.V = "admin"
	})
	_, out, _ := run(t, c, core.GuestCommand{Line: `echo "$VGO_SUDO $TERM"`, Sudo: true})
	if out != "other pre-vt100\n" {
		t.Errorf("out %q", out)
	}
	if got := s.seen(&s.execs); !slices.Equal(got, []string{"env VGO_SUDO=other sh"}) {
		t.Errorf("execs %q", got)
	}
	if got := s.seen(&s.users); !slices.Equal(got, []string{"admin"}) {
		t.Errorf("users %q", got)
	}
}

func TestInvalidShell(t *testing.T) {
	for name, shell := range map[string]string{"missing": "/no/such/sh", "reads nothing": "true"} {
		t.Run(name, func(t *testing.T) {
			_, _, c := connected(t, func(cfg *config.SSH) { cfg.Shell.V = shell })
			if err := c.WaitReady(limited(t)); !errors.Is(err, ErrInvalidShell) {
				t.Errorf("WaitReady: %v", err)
			}
			if ready, err := c.Ready(limited(t)); ready || !errors.Is(err, ErrInvalidShell) {
				t.Errorf("Ready: %v %v", ready, err)
			}
		})
	}
}

func TestMissingShellShowsWhy(t *testing.T) {
	_, _, c := connected(t, func(cfg *config.SSH) { cfg.Shell.V = "/no/such/sh" })
	status, _, errOut := run(t, c, core.GuestCommand{Line: "true"})
	if status == 0 || !strings.Contains(errOut, "/no/such/sh") {
		t.Errorf("status %d, stderr %q", status, errOut)
	}
}

func TestPTY(t *testing.T) {
	s, _, c := connected(t, func(cfg *config.SSH) { cfg.PTY.V = true })
	// stty fails without a real terminal; the output must still be only that of
	// the command, although the server echoes the script.
	status, out, errOut := run(t, c, core.GuestCommand{Line: "echo hello; echo problem >&2"})
	if status != 0 || out != "hello\nproblem\n" || errOut != "" {
		t.Errorf("status %d, out %q, err %q", status, out, errOut)
	}
	if status, _, _ = run(t, c, core.GuestCommand{Line: "false"}); status != 1 {
		t.Errorf("status %d", status)
	}
	if s.count(&s.ptys) != 2 {
		t.Errorf("ptys %d", s.count(&s.ptys))
	}
	// A command that ends the shell leaves the end of its output unknown.
	if _, err := c.Execute(limited(t), core.GuestCommand{Line: "exit 0"}); !errors.Is(err, ErrInvalidShell) {
		t.Errorf("exit in a terminal: %v", err)
	}

	s.record(func() { s.refusePty = true })
	if _, err := c.Execute(limited(t), core.GuestCommand{Line: "true"}); !errors.Is(err, ErrChannel) {
		t.Errorf("refused terminal: %v", err)
	}
}

func TestForwardEnv(t *testing.T) {
	s, m, c := connected(t, func(cfg *config.SSH) { cfg.ForwardEnv.V = []string{"VGO_A", "VGO_UNSET"} })
	c.lookupEnv = func(key string) (string, bool) { return "value of " + key, key == "VGO_A" }
	_, out, _ := run(t, c, core.GuestCommand{Line: `echo "$VGO_A"`})
	if out != "value of VGO_A\n" {
		t.Errorf("out %q", out)
	}
	if got := s.seen(&s.envs); !slices.Equal(got, []string{"VGO_A=value of VGO_A"}) {
		t.Errorf("envs %q", got)
	}
	s.record(func() { s.refuseEnv = true })
	run(t, c, core.GuestCommand{Line: "true"})
	run(t, c, core.GuestCommand{Line: "true"})
	if got := strings.Count(m.ui.text(), "refused the variable VGO_A"); got != 1 {
		t.Errorf("warned %d times: %s", got, m.ui.text())
	}
}

func TestLingeringChannelAndLostStatus(t *testing.T) {
	s, _, c := connected(t, nil)
	s.record(func() { s.linger = true })
	start := time.Now()
	status, out, _ := run(t, c, core.GuestCommand{Line: "echo done"})
	if status != 0 || out != "done\n" || time.Since(start) > 30*time.Second {
		t.Errorf("status %d out %q after %s", status, out, time.Since(start))
	}
	s.record(func() { s.linger = false })

	s.record(func() { s.noStatus = true })
	if _, err := c.Execute(limited(t), core.GuestCommand{Line: "true"}); !errors.Is(err, ErrNoExitStatus) {
		t.Errorf("no status: %v", err)
	}
	s.record(func() { s.noStatus = false })
	s.record(func() { s.killSignal = "KILL" })
	_, err := c.Execute(limited(t), core.GuestCommand{Line: "true"})
	if !errors.Is(err, ErrNoExitStatus) || !strings.Contains(err.Error(), "KILL") {
		t.Errorf("killed: %v", err)
	}
}

func TestConnectionDropsDuringCommand(t *testing.T) {
	s, _, c := connected(t, nil)
	s.drop = func(script string) bool { return strings.Contains(script, "reboot-now") }
	if _, err := c.Execute(limited(t), core.GuestCommand{Line: "echo reboot-now"}); !errors.Is(err, ErrDisconnected) {
		t.Errorf("dropped: %v", err)
	}
	// The next command connects again.
	if _, out, _ := run(t, c, core.GuestCommand{Line: "echo back"}); out != "back\n" {
		t.Errorf("out %q", out)
	}
	if got := s.seen(&s.users); len(got) != 2 {
		t.Errorf("logins %d", len(got))
	}
}

func TestReconnectsAfterIdleDrop(t *testing.T) {
	s, _, c := connected(t, nil)
	run(t, c, core.GuestCommand{Line: "true"})
	s.dropAll()
	if _, out, _ := run(t, c, core.GuestCommand{Line: "echo again"}); out != "again\n" {
		t.Errorf("out %q", out)
	}
}

func TestCancelRunningCommand(t *testing.T) {
	_, _, c := connected(t, nil)
	run(t, c, core.GuestCommand{Line: "true"})
	ctx, cancel := context.WithCancel(limited(t))
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	_, err := c.Execute(ctx, core.GuestCommand{Line: "sleep 20"})
	if !errors.Is(err, context.Canceled) || time.Since(start) > 15*time.Second {
		t.Errorf("%v after %s", err, time.Since(start))
	}
}

func TestKeepAlive(t *testing.T) {
	for _, on := range []bool{true, false} {
		s, _, c := connected(t, func(cfg *config.SSH) { cfg.KeepAlive.V = on })
		c.keepAlive = 20 * time.Millisecond
		run(t, c, core.GuestCommand{Line: "true"})
		before := s.count(&s.pings)
		time.Sleep(300 * time.Millisecond)
		if sent := s.count(&s.pings) - before; on != (sent > 2) {
			t.Errorf("keep_alive %v: %d requests", on, sent)
		}
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, os.ErrClosed }

func TestOutputThatCannotBeWritten(t *testing.T) {
	_, _, c := connected(t, nil)
	for _, command := range []core.GuestCommand{
		{Line: "echo x", Stdout: brokenWriter{}},
		{Line: "echo x >&2", Stderr: brokenWriter{}},
	} {
		if _, err := c.Execute(limited(t), command); !errors.Is(err, os.ErrClosed) {
			t.Errorf("%q: %v", command.Line, err)
		}
	}
}

// A machine that is still starting may end the shell check without a status.
func TestWaitReadyRetriesALostStatus(t *testing.T) {
	s, _, c := connected(t, nil)
	s.record(func() { s.noStatus = true })
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := c.WaitReady(ctx); !errors.Is(err, ErrNotReady) || !errors.Is(err, ErrNoExitStatus) {
		t.Errorf("WaitReady: %v", err)
	}
	if got := len(s.seen(&s.execs)); got < 2 {
		t.Errorf("tried %d times", got)
	}
}

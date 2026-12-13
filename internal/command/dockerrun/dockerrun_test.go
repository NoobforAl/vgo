package dockerrun

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/dockerexec"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

// terminal stands in for the terminal of the user.
type terminal struct {
	missing        bool
	raws, restores int
}

func (t *terminal) IsTerminal(io.Reader) bool { return !t.missing }

func (t *terminal) MakeRaw(io.Reader) (func() error, error) {
	t.raws++
	return func() error { t.restores++; return nil }, nil
}

// under runs a command with another context.
func under(ctx context.Context, cmd cli.Command) cli.Command {
	run := cmd.Run
	cmd.Run = func(_ context.Context, inv *cli.Invocation) (int, error) { return run(ctx, inv) }
	return cmd
}

func TestRun(t *testing.T) {
	h, c := harness.NewContainers(t, harness.ContainerSingle)
	c.Program = func(_ context.Context, _ string, _ core.ContainerCommand, s core.Streams) (int, error) {
		_, _ = io.WriteString(s.Stdout, "out\r\n")
		_, _ = io.WriteString(s.Stderr, "err\nno end")
		return 5, nil
	}
	// The machine does not have to exist.
	code, err := h.Run(Command(h.Registry), "--", "rails", "new", "-t", "--rm", ".")
	if code != 5 || err != nil {
		t.Fatalf("exit %d, %v\n%s", code, err, h.UI.Text())
	}
	calls := c.Calls()
	if len(calls) != 1 || calls[0].Kind != "run" || calls[0].Machine != "default" || !calls[0].Remove ||
		calls[0].Input || calls[0].Command.TTY || calls[0].Command.Interactive || calls[0].Command.Detach {
		t.Fatalf("calls %+v", calls)
	}
	if want := []string{"rails", "new", "-t", "--rm", "."}; !slices.Equal(calls[0].Command.Command, want) {
		t.Errorf("ran %q, want %q", calls[0].Command.Command, want)
	}
	var got []string
	for _, m := range h.UI.Messages() {
		if m.Kind == "detail" && m.Target == "default" {
			got = append(got, m.Text)
		}
	}
	if want := []string{"out", "err", "no end"}; !slices.Equal(got, want) {
		t.Errorf("lines %q, want %q", got, want)
	}
}

func TestOptions(t *testing.T) {
	h, c := harness.NewContainers(t, harness.ContainerSingle)
	c.Program = func(context.Context, string, core.ContainerCommand, core.Streams) (int, error) { return 3, nil }
	for _, test := range []struct {
		args                []string
		remove, detach, tty bool
		status              int
	}{
		{[]string{"--no-rm"}, false, false, false, 3},
		{[]string{"--rm=false"}, false, false, false, 3},
		{[]string{"-r=false"}, false, false, false, 3},
		{[]string{"--no-rm", "-r"}, true, false, false, 3},
		// Nothing is waited for, so there is no status to pass on.
		{[]string{"--detach"}, true, true, false, 0},
		{[]string{"--detach", "-t"}, true, true, true, 0},
		{[]string{"--detach", "--no-detach"}, true, false, false, 3},
	} {
		before := len(c.Calls())
		code, err := h.Run(command(h.Registry, &terminal{missing: true}), append(test.args, "--", "x")...)
		if code != test.status || err != nil {
			t.Errorf("%q: exit %d, %v", test.args, code, err)
		}
		calls := c.Calls()[before:]
		if len(calls) != 1 {
			t.Fatalf("%q: calls %+v", test.args, calls)
		}
		got := calls[0]
		if got.Remove != test.remove || got.Command.Detach != test.detach || got.Command.TTY != test.tty ||
			got.Command.Interactive || got.Input {
			t.Errorf("%q: ran %+v", test.args, got)
		}
	}
}

func TestCommandRequired(t *testing.T) {
	h, c := harness.NewContainers(t, harness.ContainerSingle)
	for _, args := range [][]string{nil, {"default"}, {"--detach"}} {
		code, err := h.Run(Command(h.Registry), args...)
		if code != 1 || !errors.Is(err, errCommandRequired) {
			t.Errorf("%q: exit %d, %v", args, code, err)
		}
	}
	if len(c.Calls()) != 0 {
		t.Errorf("ran %+v", c.Calls())
	}
	h.OK(Command(h.Registry), "-h")
	h.Expect("Usage: vgo docker-run", "--no-rm", "--detach")

	// "--" alone asks for the command of the machine.
	h.OK(Command(h.Registry), "--")
	if calls := c.Calls(); len(calls) != 1 || calls[0].Command.Command != nil {
		t.Errorf("calls %+v", calls)
	}
}

func TestTerminal(t *testing.T) {
	h, c := harness.NewContainers(t, harness.ContainerSingle)
	term := &terminal{}
	c.Program = func(_ context.Context, _ string, _ core.ContainerCommand, s core.Streams) (int, error) {
		_, _ = s.Stdin.Read(make([]byte, 1))
		_, _ = io.WriteString(s.Stdout, "\x1b[2Jprompt")
		return 0, errors.New("broken")
	}
	code, err := h.Run(command(h.Registry, term), "-t", "--", "bash")
	if code != 1 || err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("exit %d, %v", code, err)
	}
	if term.raws != 1 || term.restores != 1 {
		t.Errorf("terminal %+v", term)
	}
	if h.Stdout.String() != "\x1b[2Jprompt" {
		t.Errorf("output %q", h.Stdout)
	}
	if calls := c.Calls(); len(calls) != 1 || !calls[0].Command.TTY || !calls[0].Command.Interactive || !calls[0].Input {
		t.Errorf("calls %+v", calls)
	}

	code, err = h.Run(command(h.Registry, &terminal{missing: true}), "-t", "--", "bash")
	if code != 1 || !errors.Is(err, dockerexec.ErrNoTerminal) || len(c.Calls()) != 1 {
		t.Errorf("exit %d, %v", code, err)
	}
}

func TestNotDocker(t *testing.T) {
	h, c := harness.NewContainers(t, harness.ContainerSingle)
	h.OK(up.Command(h.Registry), "--provider", "fake")
	code, err := h.Run(Command(h.Registry), "--", "ls")
	if code != 1 || err != nil || len(c.Calls()) != 0 {
		t.Errorf("exit %d, %v, calls %+v", code, err, c.Calls())
	}
	h.Expect(dockerexec.NotDocker)
}

func TestSeveralMachines(t *testing.T) {
	h, c := harness.NewContainers(t, harness.ContainerMulti)
	c.Program = func(_ context.Context, machine string, _ core.ContainerCommand, _ core.Streams) (int, error) {
		if machine == "db" {
			return 9, nil
		}
		return 0, nil
	}
	code, err := h.Run(Command(h.Registry), "--", "ls")
	if code != 9 || err != nil || len(c.Calls()) != 2 {
		t.Errorf("exit %d, %v, calls %+v", code, err, c.Calls())
	}

	// A terminal means one machine: the primary one, as in Vagrant.
	code, err = h.Run(command(h.Registry, &terminal{}), "-t", "--", "sh")
	if calls := c.Calls()[2:]; code != 9 || err != nil || len(calls) != 1 || calls[0].Machine != "db" {
		t.Errorf("exit %d, %v, calls %+v", code, err, calls)
	}

	c.Program = nil
	h.OK(Command(h.Registry), "web2", "web1", "--", "ls")
	if calls := c.Calls()[3:]; len(calls) != 2 || calls[0].Machine != "web2" || calls[1].Machine != "web1" {
		t.Errorf("calls %+v", calls)
	}
}

func TestInterrupt(t *testing.T) {
	h, c := harness.NewContainers(t, harness.ContainerSingle)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.Program = func(ctx context.Context, _ string, _ core.ContainerCommand, _ core.Streams) (int, error) {
		cancel()
		<-ctx.Done()
		return 0, ctx.Err()
	}
	code, err := h.Run(under(ctx, Command(h.Registry)), "--", "sleep", "1000")
	if code != 1 || !errors.Is(err, context.Canceled) || !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("exit %d, %v", code, err)
	}
}

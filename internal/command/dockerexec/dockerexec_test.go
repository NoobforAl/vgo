package dockerexec

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/halt"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
	"github.com/NoobforAl/vgo/test/fakes"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

// terminal stands in for the terminal of the user.
type terminal struct {
	missing         bool
	failRestore     error
	raws, restores  int
	rawNow, everRaw bool
}

func (t *terminal) IsTerminal(io.Reader) bool { return !t.missing }

func (t *terminal) MakeRaw(io.Reader) (func() error, error) {
	t.raws++
	t.rawNow, t.everRaw = true, true
	return func() error {
		t.restores++
		t.rawNow = false
		return t.failRestore
	}, nil
}

func running(t *testing.T) (*harness.Harness, *fakes.Containers) {
	t.Helper()
	h, c := harness.NewContainers(t, harness.ContainerSingle)
	h.OK(up.Command(h.Registry))
	return h, c
}

// with changes the invocation a command gets.
func with(cmd cli.Command, change func(*cli.Invocation)) cli.Command {
	run := cmd.Run
	cmd.Run = func(ctx context.Context, inv *cli.Invocation) (int, error) {
		change(inv)
		return run(ctx, inv)
	}
	return cmd
}

// under runs a command with another context.
func under(ctx context.Context, cmd cli.Command) cli.Command {
	run := cmd.Run
	cmd.Run = func(_ context.Context, inv *cli.Invocation) (int, error) { return run(ctx, inv) }
	return cmd
}

func said(h *harness.Harness, kind string) []uitest.Message {
	var out []uitest.Message
	for _, m := range h.UI.Messages() {
		if m.Kind == kind {
			out = append(out, m)
		}
	}
	return out
}

func TestOptions(t *testing.T) {
	h, c := running(t)
	for _, test := range []struct {
		args  []string
		want  core.ContainerCommand
		input bool
	}{
		{[]string{"--", "ls"}, core.ContainerCommand{Command: []string{"ls"}}, false},
		{
			[]string{"-i", "-u", "root", "default", "--", "ls", "-l", "--user", "--", "-t"},
			core.ContainerCommand{Command: []string{"ls", "-l", "--user", "--", "-t"}, User: "root", Interactive: true},
			true,
		},
		{
			[]string{"-it", "--user=1000", "--", "sh"},
			core.ContainerCommand{Command: []string{"sh"}, User: "1000", Interactive: true, TTY: true},
			true,
		},
		{
			[]string{"--tty", "--interactive", "--no-interactive", "--detach", "--", "sh"},
			core.ContainerCommand{Command: []string{"sh"}, TTY: true, Detach: true},
			false,
		},
		{[]string{"--detach", "--no-detach", "--", "sh"}, core.ContainerCommand{Command: []string{"sh"}}, false},
		{
			[]string{"--detach", "-i", "--", "sh"},
			core.ContainerCommand{Command: []string{"sh"}, Interactive: true, Detach: true},
			false,
		},
	} {
		before := len(c.Calls())
		h.OK(command(h.Registry, &terminal{}), test.args...)
		calls := c.Calls()[before:]
		if len(calls) != 1 || calls[0].Kind != "exec" || calls[0].Machine != "default" {
			t.Fatalf("%q: calls %+v", test.args, calls)
		}
		got := calls[0].Command
		if !slices.Equal(got.Command, test.want.Command) || got.User != test.want.User ||
			got.Interactive != test.want.Interactive || got.TTY != test.want.TTY || got.Detach != test.want.Detach {
			t.Errorf("%q: ran %+v, want %+v", test.args, got, test.want)
		}
		if calls[0].Input != test.input {
			t.Errorf("%q: input given %v, want %v", test.args, calls[0].Input, test.input)
		}
	}
}

func TestCommandRequired(t *testing.T) {
	h, c := running(t)
	for _, args := range [][]string{nil, {"default"}, {"--"}, {"-t", "--"}} {
		code, err := h.Run(Command(h.Registry), args...)
		if code != 1 || !errors.Is(err, errCommandRequired) {
			t.Errorf("%q: exit %d, %v", args, code, err)
		}
	}
	if len(c.Calls()) != 0 {
		t.Errorf("ran %+v", c.Calls())
	}
	// Help needs no command.
	h.OK(Command(h.Registry), "--help")
	h.Expect("Usage: vgo docker-exec", "--no-detach", "--user")
}

func TestExitStatus(t *testing.T) {
	h, c := running(t)
	c.Program = func(context.Context, string, core.ContainerCommand, core.Streams) (int, error) { return 42, nil }
	code, err := h.Run(Command(h.Registry), "--", "false")
	if code != 42 || err != nil {
		t.Errorf("exit %d, %v", code, err)
	}

	broken := errors.New("the engine is gone")
	c.Program = func(context.Context, string, core.ContainerCommand, core.Streams) (int, error) { return 0, broken }
	code, err = h.Run(Command(h.Registry), "--", "true")
	if code != 1 || !errors.Is(err, broken) || !strings.Contains(err.Error(), `machine "default"`) {
		t.Errorf("exit %d, %v", code, err)
	}
}

func output(_ context.Context, _ string, _ core.ContainerCommand, s core.Streams) (int, error) {
	_, _ = io.WriteString(s.Stdout, "one\r\ntw")
	_, _ = io.WriteString(s.Stderr, "bad\n")
	_, _ = io.WriteString(s.Stdout, "o\n\nlast")
	return 0, nil
}

func TestPrefix(t *testing.T) {
	h, c := running(t)
	c.Program = output
	h.OK(Command(h.Registry), "--", "x")
	var got []string
	for _, m := range said(h, "output") {
		if m.Target != "default" {
			t.Errorf("%q said for %q", m.Text, m.Target)
		}
		got = append(got, m.Text)
	}
	if want := []string{"one", "two", "", "last"}; !slices.Equal(got, want) {
		t.Errorf("lines %q, want %q", got, want)
	}
	if got := h.UI.Text("error"); got != "bad" {
		t.Errorf("standard error %q", got)
	}
	if h.Stdout.Len() != 0 {
		t.Errorf("written past the prefix: %q", h.Stdout)
	}
}

func TestNoPrefix(t *testing.T) {
	h, c := running(t)
	c.Program = output
	var errOut strings.Builder
	cmd := with(Command(h.Registry), func(inv *cli.Invocation) { inv.Stderr = &errOut })
	h.OK(cmd, "--no-prefix", "--", "x")
	if got, want := h.Stdout.String(), "one\r\ntwo\n\nlast"; got != want {
		t.Errorf("standard output %q, want %q", got, want)
	}
	if errOut.String() != "bad\n" {
		t.Errorf("standard error %q", errOut.String())
	}
	if len(said(h, "output")) != 0 {
		t.Errorf("also said: %s", h.UI.Text())
	}
}

func TestNotRunning(t *testing.T) {
	for name, prepare := range map[string]func(*testing.T) (*harness.Harness, *fakes.Containers){
		"not created": func(t *testing.T) (*harness.Harness, *fakes.Containers) {
			return harness.NewContainers(t, harness.ContainerSingle)
		},
		"halted": func(t *testing.T) (*harness.Harness, *fakes.Containers) {
			h, c := running(t)
			h.OK(halt.Command(h.Registry))
			return h, c
		},
	} {
		h, c := prepare(t)
		code, err := h.Run(Command(h.Registry), "--", "ls")
		if code != 1 || err != nil || len(c.Calls()) != 0 {
			t.Errorf("%s: exit %d, %v, calls %+v", name, code, err, c.Calls())
		}
		h.Expect(notRunning)
	}
}

func TestNotDocker(t *testing.T) {
	h, c := harness.NewContainers(t, harness.ContainerSingle)
	h.OK(up.Command(h.Registry), "--provider", "fake")
	code, err := h.Run(Command(h.Registry), "--", "ls")
	if code != 1 || err != nil || len(c.Calls()) != 0 {
		t.Errorf("exit %d, %v, calls %+v", code, err, c.Calls())
	}
	h.Expect(NotDocker)
}

// A machine of another provider is skipped and the rest still run.
func TestMixedProviders(t *testing.T) {
	h, c := harness.NewContainers(t, harness.ContainerMulti)
	h.OK(up.Command(h.Registry), "--provider", "fake", "web1")
	h.OK(up.Command(h.Registry), "db", "web2")
	h.OK(Command(h.Registry), "--", "ls")
	var ran []string
	for _, call := range c.Calls() {
		ran = append(ran, call.Machine)
	}
	if want := []string{"db", "web2"}; !slices.Equal(ran, want) {
		t.Errorf("ran on %q, want %q", ran, want)
	}
	skipped := said(h, "output")
	if len(skipped) != 1 || skipped[0].Target != "web1" || skipped[0].Text != NotDocker {
		t.Errorf("said %+v", skipped)
	}
}

func TestSeveralMachines(t *testing.T) {
	h, c := harness.NewContainers(t, harness.ContainerMulti)
	h.OK(up.Command(h.Registry), "web1", "db", "web2")
	c.Program = func(_ context.Context, machine string, _ core.ContainerCommand, _ core.Streams) (int, error) {
		if machine == "db" {
			return 7, nil
		}
		return 0, nil
	}
	code, err := h.Run(Command(h.Registry), "--", "ls")
	if code != 7 || err != nil || len(c.Calls()) != 2 {
		t.Errorf("exit %d, %v, calls %+v", code, err, c.Calls())
	}

	// Input can go to one machine only.
	before := len(c.Calls())
	code, err = h.Run(Command(h.Registry), "-i", "--", "cat")
	if code != 1 || !errors.Is(err, errOneInput) || len(c.Calls()) != before {
		t.Errorf("exit %d, %v", code, err)
	}

	// A terminal means one machine: the primary one, as in Vagrant.
	c.Program = nil
	h.OK(command(h.Registry, &terminal{}), "-it", "--", "sh")
	if calls := c.Calls()[before:]; len(calls) != 1 || calls[0].Machine != "db" {
		t.Errorf("calls %+v", calls)
	}
}

func TestRawTerminal(t *testing.T) {
	h, c := running(t)
	term := &terminal{}
	c.Program = func(_ context.Context, _ string, _ core.ContainerCommand, s core.Streams) (int, error) {
		if term.everRaw {
			t.Error("raw before the program read anything")
		}
		buf := make([]byte, 8)
		for range 2 {
			n, _ := s.Stdin.Read(buf)
			_, _ = s.Stdout.Write(buf[:n])
		}
		if !term.rawNow {
			t.Error("not raw while the program reads")
		}
		return 3, nil
	}
	cmd := with(command(h.Registry, term), func(inv *cli.Invocation) { inv.Stdin = strings.NewReader("hello") })
	code, err := h.Run(cmd, "-it", "--", "sh")
	if code != 3 || err != nil || term.raws != 1 || term.restores != 1 || term.rawNow {
		t.Errorf("exit %d, %v, terminal %+v", code, err, term)
	}
	if h.Stdout.String() != "hello" {
		t.Errorf("output %q", h.Stdout)
	}
}

// Without input, or without waiting, the terminal stays as it is.
func TestNoRawTerminal(t *testing.T) {
	h, c := running(t)
	for _, args := range [][]string{
		{"-t", "--", "top"}, {"-i", "--", "cat"}, {"-it", "--detach", "--", "sh"},
	} {
		// No terminal is needed for any of them.
		term := &terminal{missing: true}
		h.OK(command(h.Registry, term), args...)
		if term.raws != 0 {
			t.Errorf("%q: made raw", args)
		}
	}
	if len(c.Calls()) != 3 {
		t.Errorf("calls %+v", c.Calls())
	}
}

func TestNoTerminal(t *testing.T) {
	h, c := running(t)
	code, err := h.Run(command(h.Registry, &terminal{missing: true}), "-it", "--", "sh")
	if code != 1 || !errors.Is(err, ErrNoTerminal) || len(c.Calls()) != 0 {
		t.Errorf("exit %d, %v, calls %+v", code, err, c.Calls())
	}
}

func TestTerminalRestored(t *testing.T) {
	h, c := running(t)
	read := func(s core.Streams) { _, _ = s.Stdin.Read(make([]byte, 1)) }

	t.Run("error", func(t *testing.T) {
		term := &terminal{}
		c.Program = func(_ context.Context, _ string, _ core.ContainerCommand, s core.Streams) (int, error) {
			read(s)
			return 0, errors.New("broken")
		}
		if code, err := h.Run(command(h.Registry, term), "-it", "--", "sh"); code != 1 || err == nil {
			t.Errorf("exit %d, %v", code, err)
		}
		if term.restores != 1 {
			t.Errorf("terminal %+v", term)
		}
	})

	t.Run("panic", func(t *testing.T) {
		term := &terminal{}
		c.Program = func(_ context.Context, _ string, _ core.ContainerCommand, s core.Streams) (int, error) {
			read(s)
			panic("boom")
		}
		defer func() {
			if recover() == nil || term.restores != 1 {
				t.Errorf("terminal %+v", term)
			}
		}()
		_, _ = h.Run(command(h.Registry, term), "-it", "--", "sh")
	})

	t.Run("cancelled", func(t *testing.T) {
		term := &terminal{}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c.Program = func(ctx context.Context, _ string, _ core.ContainerCommand, s core.Streams) (int, error) {
			read(s)
			cancel()
			<-ctx.Done()
			return 0, errors.New("connection closed")
		}
		code, err := h.Run(under(ctx, command(h.Registry, term)), "-it", "--", "sh")
		if code != 1 || !errors.Is(err, action.ErrInterrupted) || !errors.Is(err, context.Canceled) {
			t.Errorf("exit %d, %v", code, err)
		}
		if term.restores != 1 {
			t.Errorf("terminal %+v", term)
		}
	})

	t.Run("cannot restore", func(t *testing.T) {
		term := &terminal{failRestore: errors.New("no console")}
		c.Program = func(_ context.Context, _ string, _ core.ContainerCommand, s core.Streams) (int, error) {
			read(s)
			return 0, nil
		}
		code, err := h.Run(command(h.Registry, term), "-it", "--", "sh")
		if code != 1 || !errors.Is(err, term.failRestore) {
			t.Errorf("exit %d, %v", code, err)
		}
	})
}

// A read that is still waiting when the program has ended must not turn the
// terminal raw again.
func TestLateRead(t *testing.T) {
	term := &terminal{}
	raw := &rawInput{terminal: term, in: strings.NewReader("x")}
	if err := raw.close(); err != nil {
		t.Fatal(err)
	}
	if n, err := raw.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) || term.raws != 0 {
		t.Errorf("read %d, %v, terminal %+v", n, err, term)
	}
}

func TestPrefixWithTerminal(t *testing.T) {
	h, c := running(t)
	c.Program = func(_ context.Context, _ string, _ core.ContainerCommand, s core.Streams) (int, error) {
		_, _ = io.WriteString(s.Stdout, "\x1b[2Jscreen")
		return 0, nil
	}
	h.OK(Command(h.Registry), "-t", "--", "top")
	if h.Stdout.String() != "\x1b[2Jscreen" || h.UI.Text("warn") != "" {
		t.Errorf("output %q, warnings %q", h.Stdout, h.UI.Text("warn"))
	}
	h.OK(Command(h.Registry), "-t", "--prefix", "--", "top")
	if h.UI.Text("warn") != noPrefix {
		t.Errorf("warnings %q", h.UI.Text("warn"))
	}
}

func TestLocalTerminalOfNoFile(t *testing.T) {
	r := strings.NewReader("")
	if (Local{}).IsTerminal(r) {
		t.Error("a string is no terminal")
	}
	if _, err := (Local{}).MakeRaw(r); !errors.Is(err, ErrNoTerminal) {
		t.Errorf("raw: %v", err)
	}
}

func TestLongLine(t *testing.T) {
	var got []int
	lines := NewLines(func(s string) { got = append(got, len(s)) })
	n, err := lines.Write([]byte(strings.Repeat("a", 2*maxLine+5)))
	lines.Flush()
	if err != nil || n != 2*maxLine+5 || !slices.Equal(got, []int{maxLine, maxLine, 5}) {
		t.Errorf("wrote %d, %v, lines of %v", n, err, got)
	}
}

package dockerlogs

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/dockerexec"
	"github.com/NoobforAl/vgo/internal/command/halt"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

func logged(_ context.Context, machine string, _ bool, s core.Streams) error {
	_, _ = io.WriteString(s.Stdout, machine+" started\n")
	_, _ = io.WriteString(s.Stderr, machine+" warns\r\n")
	_, _ = io.WriteString(s.Stdout, "no end")
	return nil
}

func running(t *testing.T, vagrantfile string, names ...string) (*harness.Harness, *fakes.Containers) {
	t.Helper()
	h, c := harness.NewContainers(t, vagrantfile)
	h.OK(up.Command(h.Registry), names...)
	c.Logs = logged
	return h, c
}

// under runs a command with another context.
func under(ctx context.Context, cmd cli.Command) cli.Command {
	run := cmd.Run
	cmd.Run = func(_ context.Context, inv *cli.Invocation) (int, error) { return run(ctx, inv) }
	return cmd
}

func lines(h *harness.Harness) []string {
	var out []string
	for _, m := range h.UI.Messages() {
		if m.Kind == "output" {
			out = append(out, m.Target+": "+m.Text)
		}
	}
	return out
}

func TestLogs(t *testing.T) {
	h, c := running(t, harness.ContainerSingle)
	h.OK(Command(h.Registry))
	want := []string{"default: default started", "default: default warns", "default: no end"}
	if got := lines(h); !slices.Equal(got, want) {
		t.Errorf("lines %q, want %q", got, want)
	}
	h.OK(Command(h.Registry), "--follow", "default")
	calls := c.Calls()
	if len(calls) != 2 || calls[0].Follow || !calls[1].Follow || calls[0].Input {
		t.Errorf("calls %+v", calls)
	}
	h.OK(Command(h.Registry), "--follow", "--no-follow")
	if calls := c.Calls(); calls[len(calls)-1].Follow {
		t.Error("followed after --no-follow")
	}
}

func TestNoPrefix(t *testing.T) {
	h, _ := running(t, harness.ContainerSingle)
	h.OK(Command(h.Registry), "--no-prefix")
	if got, want := h.Stdout.String(), "default started\ndefault warns\r\nno end"; got != want {
		t.Errorf("output %q, want %q", got, want)
	}
	if got := lines(h); len(got) != 0 {
		t.Errorf("also said %q", got)
	}
}

// A container that has stopped still has its logs.
func TestStopped(t *testing.T) {
	h, c := running(t, harness.ContainerSingle)
	h.OK(halt.Command(h.Registry))
	h.OK(Command(h.Registry))
	if len(c.Calls()) != 1 {
		t.Errorf("calls %+v", c.Calls())
	}
}

func TestNothingToRead(t *testing.T) {
	h, c := harness.NewContainers(t, harness.ContainerSingle)
	code, err := h.Run(Command(h.Registry))
	if code != 1 || err != nil {
		t.Errorf("not created: exit %d, %v", code, err)
	}
	h.Expect(notCreated)

	h.OK(up.Command(h.Registry), "--provider", "fake")
	code, err = h.Run(Command(h.Registry))
	if code != 1 || err != nil || len(c.Calls()) != 0 {
		t.Errorf("not docker: exit %d, %v, calls %+v", code, err, c.Calls())
	}
	h.Expect(dockerexec.NotDocker)
}

// One machine without logs does not keep the others from being read.
func TestSomeSkipped(t *testing.T) {
	h, c := harness.NewContainers(t, harness.ContainerMulti)
	c.Logs = logged
	h.OK(up.Command(h.Registry), "--provider", "fake", "web1")
	h.OK(up.Command(h.Registry), "db")
	h.OK(Command(h.Registry))
	if calls := c.Calls(); len(calls) != 1 || calls[0].Machine != "db" {
		t.Errorf("calls %+v", calls)
	}
	h.Expect(dockerexec.NotDocker, notCreated, "db started")
}

func TestError(t *testing.T) {
	h, c := running(t, harness.ContainerSingle)
	broken := errors.New("the log driver keeps none")
	c.Logs = func(context.Context, string, bool, core.Streams) error { return broken }
	code, err := h.Run(Command(h.Registry))
	if code != 1 || !errors.Is(err, broken) || !strings.Contains(err.Error(), `machine "default"`) {
		t.Errorf("exit %d, %v", code, err)
	}
}

// Followed containers are read at the same time, and their lines stay whole.
func TestFollowSeveral(t *testing.T) {
	h, c := running(t, harness.ContainerMulti, "db", "web1")
	var all sync.WaitGroup
	all.Add(2)
	c.Logs = func(_ context.Context, machine string, _ bool, s core.Streams) error {
		_, _ = io.WriteString(s.Stdout, machine+" ")
		// Neither returns before both are being read.
		all.Done()
		all.Wait()
		_, _ = io.WriteString(s.Stdout, "ready\n")
		return nil
	}
	h.OK(Command(h.Registry), "--follow", "--no-prefix")
	got := strings.Split(strings.TrimSuffix(h.Stdout.String(), "\n"), "\n")
	slices.Sort(got)
	if want := []string{"db ready", "web1 ready"}; !slices.Equal(got, want) {
		t.Errorf("lines %q, want %q", got, want)
	}
}

// One that fails is said at once, while the others go on.
func TestFollowOneFails(t *testing.T) {
	h, c := running(t, harness.ContainerMulti, "db", "web1")
	// The deadline is only for a command that keeps the failure to itself.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c.Logs = func(ctx context.Context, machine string, _ bool, _ core.Streams) error {
		if machine == "web1" {
			return errors.New("gone")
		}
		// This one is still being followed when the other's failure is said.
		for ctx.Err() == nil && !strings.Contains(h.UI.Text("error"), "gone") {
			time.Sleep(time.Millisecond)
		}
		cancel()
		return ctx.Err()
	}
	code, err := h.Run(under(ctx, Command(h.Registry)), "--follow")
	if code != 1 || !errors.Is(err, context.Canceled) {
		t.Errorf("exit %d, %v", code, err)
	}
	h.Expect(`machine "web1": gone`)
}

func TestInterrupt(t *testing.T) {
	h, c := running(t, harness.ContainerSingle)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.Logs = func(ctx context.Context, _ string, _ bool, s core.Streams) error {
		_, _ = io.WriteString(s.Stdout, "half a line")
		cancel()
		<-ctx.Done()
		return errors.New("connection closed")
	}
	code, err := h.Run(under(ctx, Command(h.Registry)), "--follow")
	// The application says nothing about an error of the cancelled context.
	if code != 1 || !errors.Is(err, context.Canceled) || !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("exit %d, %v", code, err)
	}
	if got := lines(h); !slices.Equal(got, []string{"default: half a line"}) {
		t.Errorf("lines %q", got)
	}
	if h.UI.Text("error") != "" {
		t.Errorf("errors %q", h.UI.Text("error"))
	}
}

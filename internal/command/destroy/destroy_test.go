package destroy

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

func running(t *testing.T, vagrantfile string) *harness.Harness {
	t.Helper()
	h := harness.New(t, vagrantfile)
	h.OK(up.Command(h.Registry))
	return h
}

func TestConfirmation(t *testing.T) {
	for _, tt := range []struct {
		name    string
		answers []string
		asked   int
		code    int
		left    int
	}{
		{"yes", []string{"y"}, 1, 0, 0},
		{"capital yes", []string{"Y"}, 1, 0, 0},
		{"no", []string{"n"}, 1, 1, 1},
		{"asked again", []string{"", "yes", "what", "y"}, 4, 0, 0},
		{"never an answer", slices.Repeat([]string{""}, maxAsks+1), maxAsks, 1, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := running(t, harness.Single)
			h.Answers = tt.answers
			code, err := h.Run(Command(h.Registry))
			if err != nil || code != tt.code {
				t.Fatalf("exit %d, %v", code, err)
			}
			asked := h.Questions()
			if len(asked) != tt.asked || asked[0] != "Are you sure you want to destroy the 'default' VM? [y/N] " {
				t.Errorf("asked %q", asked)
			}
			if got := len(h.World.Machines()); got != tt.left {
				t.Errorf("%d machines left, want %d", got, tt.left)
			}
			if tt.left == 1 {
				h.Expect("The VM 'default' will not be destroyed, since the confirmation\nwas declined.")
			}
		})
	}
}

func TestForceAndGraceful(t *testing.T) {
	for _, tt := range []struct {
		args      []string
		forceHalt bool
	}{
		{[]string{"-f"}, true},
		{[]string{"--force", "--graceful"}, false},
		{[]string{"-f", "-g"}, false},
	} {
		h := running(t, harness.Single)
		h.OK(Command(h.Registry), tt.args...)
		if len(h.Questions()) != 0 || len(h.World.Machines()) != 0 {
			t.Errorf("%v: asked %q, left %v", tt.args, h.Questions(), h.World.Machines())
		}
		if got, _ := h.World.Told("default", "destroy"); got.ForceHalt != tt.forceHalt {
			t.Errorf("%v: told %+v", tt.args, got)
		}
		if _, err := os.Stat(filepath.Join(h.Root, ".vgo", "machines", "default")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%v: the machine data is still there: %v", tt.args, err)
		}
	}
}

func TestWithoutTerminal(t *testing.T) {
	h := running(t, harness.Single)
	h.NoTTY = true
	if _, err := h.Run(Command(h.Registry)); !errors.Is(err, errRequiresForce) {
		t.Errorf("got %v", err)
	}
	if len(h.World.Machines()) != 1 {
		t.Fatal("destroyed without a confirmation")
	}
	h.OK(Command(h.Registry), "-f")
}

func TestExitStatusOfSeveralMachines(t *testing.T) {
	h := running(t, harness.Multi)
	// web2 does not exist; db is asked first of the others, in reverse order.
	h.Answers = []string{"y", "n"}
	code, err := h.Run(Command(h.Registry))
	if err != nil || code != 2 {
		t.Fatalf("exit %d, %v", code, err)
	}
	h.Expect("VM not created. Moving on...")
	want := []string{
		"Are you sure you want to destroy the 'db' VM? [y/N] ",
		"Are you sure you want to destroy the 'web1' VM? [y/N] ",
	}
	if got := h.Questions(); !slices.Equal(got, want) {
		t.Errorf("asked %q", got)
	}
}

func TestNotCreated(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(Command(h.Registry))
	h.Expect("VM not created. Moving on...")
	if len(h.Questions()) != 0 {
		t.Error("asked about a machine that does not exist")
	}
}

func TestMachineRemovedBehindOurBack(t *testing.T) {
	h := running(t, harness.Single)
	for id := range h.World.Machines() {
		h.World.Set(id, core.StateNotCreated)
	}
	h.OK(Command(h.Registry))
	if len(h.Questions()) != 0 {
		t.Error("asked about a machine that does not exist")
	}
	if _, err := os.Stat(filepath.Join(h.Root, ".vgo", "machines", "default")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the machine data is still there: %v", err)
	}
}

func TestParallelForces(t *testing.T) {
	defer func(d time.Duration) { parallelGrace = d }(parallelGrace)
	parallelGrace = time.Millisecond
	h := running(t, harness.Single)
	h.OK(Command(h.Registry), "--parallel")
	h.Expect("automatically enables `--force`")
	if len(h.Questions()) != 0 || len(h.World.Machines()) != 0 {
		t.Errorf("asked %q, left %v", h.Questions(), h.World.Machines())
	}

	parallelGrace = time.Hour
	h = running(t, harness.Single)
	close(h.Interrupt)
	if _, err := h.Run(Command(h.Registry), "--parallel"); !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("got %v", err)
	}
	if got := h.World.Machines(); len(got) != 1 {
		t.Errorf("destroyed although cancelled: %v", got)
	}
}

func TestFailure(t *testing.T) {
	h := running(t, harness.Single)
	broken := errors.New("broken")
	h.World.Inject("", fakes.StepPowerOff, fakes.Fault{Err: broken})
	if code, err := h.Run(Command(h.Registry), "-f"); code != 1 || !errors.Is(err, broken) {
		t.Errorf("exit %d, %v", code, err)
	}
}

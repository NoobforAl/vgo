package halt

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

func TestHalt(t *testing.T) {
	for _, tt := range []struct {
		args  []string
		force bool
	}{{nil, false}, {[]string{"-f"}, true}, {[]string{"--force"}, true}} {
		h := harness.New(t, harness.Single)
		h.OK(up.Command(h.Registry))
		h.OK(Command(h.Registry), tt.args...)
		for id, state := range h.World.Machines() {
			if state != fakes.PowerOff {
				t.Errorf("%s is %s", id, state)
			}
		}
		if got, _ := h.World.Told("default", "halt"); got.ForceHalt != tt.force {
			t.Errorf("%v: told %+v", tt.args, got)
		}
	}
}

func TestHaltNotCreated(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(Command(h.Registry))
	h.Expect("VM not created. Moving on...")
	if _, ran := h.World.Told("default", "halt"); ran {
		t.Error("the halt action ran on a machine that does not exist")
	}
}

func TestHaltClearsAMachineRemovedBehindOurBack(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(up.Command(h.Registry))
	for id := range h.World.Machines() {
		h.World.Set(id, core.StateNotCreated)
	}
	h.OK(Command(h.Registry))
	if _, err := os.Stat(filepath.Join(h.Root, ".vgo", "machines", "default")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the machine data is still there: %v", err)
	}
}

func TestHaltGoesInReverse(t *testing.T) {
	h := harness.New(t, harness.Multi)
	h.OK(up.Command(h.Registry))
	h.OK(Command(h.Registry))
	var order []string
	for _, m := range h.UI.Messages() {
		if m.Text == "action,halt,start" || strings.HasPrefix(m.Text, "VM not created") {
			order = append(order, m.Target)
		}
	}
	if want := []string{"web2", "db", "web1"}; !slices.Equal(order, want) {
		t.Errorf("halted in the order %v, want %v", order, want)
	}
	if _, err := h.Run(Command(h.Registry), "nope"); !errors.Is(err, core.ErrMachineNotFound) {
		t.Errorf("unknown name: %v", err)
	}
}

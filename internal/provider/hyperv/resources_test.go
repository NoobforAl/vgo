package hyperv

import (
	"errors"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/hostcheck"
)

// budget checks the host of the harness, which has four processors and 4096 MB
// free, as "up" does.
func (h *harness) budget() func(*action.Run) {
	b := hostcheck.New(hostcheck.Options{Platform: h.platform()})
	return func(r *action.Run) { core.ResourcesKey.Set(r, b) }
}

func TestUpChecksTheMemory(t *testing.T) {
	big := vagrantfile(`  config.vm.provider "hyperv" do |v|
    v.memory = 8192
    v.cpus = 8
  end`)

	h := newHarness(t, big)
	h.addBox(defaultBox())
	h.ui.Answers = []string{""}
	if _, err := h.run("up", h.budget()); !errors.Is(err, hostcheck.ErrResources) {
		t.Fatalf("up = %v\n%s", err, h.ui.Text())
	}
	// A refusal comes before anything is made.
	if took := h.host.took(); len(took) != 0 {
		t.Errorf("Hyper-V saw %q", took)
	}

	// A smaller size is what the machine is configured with.
	h = newHarness(t, big)
	h.addBox(defaultBox())
	h.ui.Answers = []string{"2", "2048", "2"}
	h.do("up", h.budget())
	if in := h.only().configured[0]; in.Memory != 2048 || in.Processors != 2 {
		t.Errorf("configured with %d MB and %d processors\n%s", in.Memory, in.Processors, h.ui.Text())
	}
}

// Without a size in the configuration nothing is known, so nothing is asked.
func TestUpWithoutASizeAsksNothing(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	h.do("up", h.budget())
	if in := h.only().configured[0]; in.Memory != 0 || in.Processors != 0 {
		t.Errorf("configured %+v", in)
	}
}

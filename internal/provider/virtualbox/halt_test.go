// SPDX-License-Identifier: MIT

package virtualbox

import (
	"errors"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

// created returns a harness with a running machine and the machine of another.
func created(t *testing.T) (h *harness, id string, other *fakeVM) {
	t.Helper()
	h = newHarness(t, project)
	h.addBox()
	id = h.up().ID()
	return h, id, h.vbox.add("other", "running")
}

func (h *harness) state(id string) string {
	for _, vm := range h.vbox.machines() {
		if vm.id == id {
			return vm.state
		}
	}
	return ""
}

func forced(force bool) func(*action.Run) {
	return func(r *action.Run) { core.ForceHaltKey.Set(r, force) }
}

func TestHalt(t *testing.T) {
	tests := []struct {
		name     string
		prepare  func(h *harness, id string)
		force    bool
		halted   int    // how often the guest was asked
		poweroff bool   // whether VirtualBox turned it off
		says     string // part of the output
	}{
		{"graceful", nil, false, 1, false, "Attempting graceful shutdown of VM..."},
		{"forced by the user", nil, true, 0, true, "Forcing shutdown of VM..."},
		{"the guest ignores it", func(h *harness, _ string) { h.guest.noHalt = true }, false, 1, true,
			"Forcing shutdown of VM..."},
		{"the request fails", func(h *harness, _ string) { h.guest.haltErr = errors.New("sudo asks") }, false, 1, true,
			"sudo asks"},
		{"no connection", func(h *harness, _ string) { h.guest.unready = true }, false, 0, true,
			"Guest communication could not be established!"},
		{"paused", func(h *harness, id string) { h.vbox.setState(id, "paused") }, false, 1, false,
			"Unpausing the VM..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, id, other := created(t)
			if tt.prepare != nil {
				tt.prepare(h, id)
			}
			before := h.now()
			m, err := h.run("halt", forced(tt.force))
			if err != nil {
				t.Fatal(err)
			}
			if h.state(id) != "poweroff" || h.state(other.id) != "running" || m.ID() != id {
				t.Errorf("state %q, other %q, ID %q", h.state(id), h.state(other.id), m.ID())
			}
			if h.guest.halted != tt.halted {
				t.Errorf("the guest was asked %d times, want %d", h.guest.halted, tt.halted)
			}
			if got := len(h.vbox.ran("controlvm "+id+" poweroff")) > 0; got != tt.poweroff {
				t.Errorf("poweroff = %v, want %v", got, tt.poweroff)
			}
			if !strings.Contains(h.ui.Text(), tt.says) {
				t.Errorf("output lacks %q:\n%s", tt.says, h.ui.Text())
			}
			// Vagrant waits graceful_halt_timeout, 60 seconds, for the guest.
			if tt.name == "the guest ignores it" && h.now().Sub(before).Seconds() < 60 {
				t.Errorf("waited only %v", h.now().Sub(before))
			}
		})
	}
}

func TestHaltOfASavedMachine(t *testing.T) {
	h, id, _ := created(t)
	h.vbox.setState(id, "saved")
	if _, err := h.run("halt"); err != nil {
		t.Fatal(err)
	}
	if len(h.vbox.ran("discardstate "+id)) != 1 || h.guest.halted != 0 || h.state(id) != "poweroff" {
		t.Errorf("state %q, changes %q", h.state(id), h.vbox.changes())
	}
}

func TestDestroy(t *testing.T) {
	h, id, other := created(t)
	m, err := h.run("destroy", flag(core.ForceHaltKey))
	if err != nil {
		t.Fatal(err)
	}
	if vm := h.only(); vm.id != other.id || vm.state != "running" {
		t.Errorf("left: %+v", vm)
	}
	if m.ID() != "" {
		t.Errorf("the ID %q is still recorded", m.ID())
	}
	deleted := h.vbox.ran("unregistervm ")
	if len(deleted) != 1 || deleted[0] != "unregistervm "+id+" --delete" {
		t.Errorf("deleted with %q", deleted)
	}
}

func TestDestroyAndHaltWithoutAMachine(t *testing.T) {
	for _, name := range []string{"halt", "destroy"} {
		h := newHarness(t, project)
		h.vbox.add("other", "running")
		if _, err := h.run("halt"); err != nil {
			t.Fatal(err)
		}
		if _, err := h.run("destroy"); err != nil {
			t.Fatal(err)
		}
		if ran := h.vbox.changes(); len(ran) != 0 {
			t.Errorf("%s ran %q", name, ran)
		}
		if !strings.Contains(h.ui.Text(), notCreatedMessage) {
			t.Errorf("output:\n%s", h.ui.Text())
		}
	}
}

func TestDestroyKeepsTheRecordWhenDeletingFails(t *testing.T) {
	h, id, _ := created(t)
	h.vbox.fail["unregistervm "] = &failure{stderr: "VBoxManage: error: locked", times: -1}
	m, err := h.run("destroy", flag(core.ForceHaltKey))
	if err == nil {
		t.Fatal("destroy worked")
	}
	if m.ID() != id {
		t.Errorf("recorded ID = %q, want %q", m.ID(), id)
	}
}

func TestAnotherUsersMachine(t *testing.T) {
	h, _, _ := created(t)
	m := h.machine()
	if err := m.Data().WriteFile(creatorFile, []byte("123456")); err != nil {
		t.Fatal(err)
	}
	before := len(h.vbox.changes())
	if _, err := h.run("destroy"); !errors.Is(err, ErrUserMismatch) {
		t.Errorf("destroy = %v, want ErrUserMismatch", err)
	}
	if after := h.vbox.changes(); len(after) != before {
		t.Errorf("ran %q", after[before:])
	}
}

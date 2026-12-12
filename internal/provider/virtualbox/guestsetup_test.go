// SPDX-License-Identifier: MIT

package virtualbox

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

const provisioned = `config.vm.provision "shell", inline: "true"`

func TestUpChecksBeforeAnythingIsCreated(t *testing.T) {
	refused := errors.New("not possible")
	for name, set := range map[string]func(*harness){
		"folders":      func(h *harness) { h.folders.checkErr = refused },
		"provisioning": func(h *harness) { h.provisioning.checkErr = refused },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, project)
			h.addBox()
			set(h)
			if _, err := h.run("up"); !errors.Is(err, refused) {
				t.Errorf("up = %v", err)
			}
			if ran := h.vbox.changes(); len(ran) != 0 {
				t.Errorf("ran %q", ran)
			}
		})
	}
}

func TestUpProvisionsAsTheStateAsks(t *testing.T) {
	tests := []struct {
		state string
		runs  bool
		mount bool // the folders are set up again
	}{
		{"running", true, false},
		{"saved", true, false},
		{"paused", false, false},
		{"poweroff", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.state, func(t *testing.T) {
			h := newHarness(t, configured(provisioned))
			h.addBox()
			id := h.up().ID()
			h.vbox.setState(id, tt.state)
			runs, mounts := len(h.provisioning.requests), len(h.folders.enabled)
			h.up()
			if got := len(h.provisioning.requests) > runs; got != tt.runs {
				t.Errorf("provisioned: %t, want %t", got, tt.runs)
			}
			if got := len(h.folders.enabled) > mounts; got != tt.mount {
				t.Errorf("folders enabled: %t, want %t", got, tt.mount)
			}
		})
	}
}

func TestUpOfARunningMachineWithoutProvisionersDoesNotConnect(t *testing.T) {
	h := newHarness(t, project)
	h.addBox()
	h.up()
	detected := len(h.guest.detected)
	h.up()
	if len(h.guest.detected) != detected || len(h.provisioning.requests) != 1 {
		t.Errorf("detected %d times, provisioned %d times", len(h.guest.detected), len(h.provisioning.requests))
	}
}

func TestARebootSetsTheFoldersUpAgain(t *testing.T) {
	h := newHarness(t, configured(provisioned))
	h.addBox()
	h.provisioning.reboots = true
	h.up()
	if len(h.folders.enabled) != 2 {
		t.Errorf("folders enabled %d times, want 2", len(h.folders.enabled))
	}
}

func TestUpKeepsAMachineThatAnsweredAndThenFailed(t *testing.T) {
	// A plain error, as from a lost connection in the middle of a provisioner.
	failed := errors.New("connection lost")
	h := newHarness(t, configured(provisioned))
	h.addBox()
	h.provisioning.runErr = failed
	m, err := h.run("up")
	if !errors.Is(err, failed) {
		t.Fatalf("up = %v", err)
	}
	if vm := h.only(); m.ID() != vm.id || vm.state != "running" {
		t.Errorf("recorded %q, machine %+v", m.ID(), vm)
	}

	t.Run("interrupted", func(t *testing.T) {
		h := newHarness(t, configured(provisioned))
		h.addBox()
		h.provisioning.runErr = action.ErrInterrupted
		if _, err := h.run("up"); !errors.Is(err, action.ErrInterrupted) {
			t.Fatalf("up = %v", err)
		}
		if left := h.vbox.machines(); len(left) != 0 {
			t.Errorf("left over: %+v", left)
		}
	})
}

func TestUpNeedsAGuestThatCan(t *testing.T) {
	for what, body := range map[string]string{
		"setting the hostname": `config.vm.hostname = "web"`,
		"configuring networks": `config.vm.network "private_network", type: "dhcp", virtualbox__intnet: true`,
	} {
		t.Run(what, func(t *testing.T) {
			h := newHarness(t, configured(body))
			h.addBox()
			h.plain = true
			if _, err := h.run("up"); !errors.Is(err, ErrGuestCapability) || !strings.Contains(err.Error(), what) {
				t.Errorf("up = %v", err)
			}
		})
	}
}

func TestUpLeavesTheGuestAloneWhenAsked(t *testing.T) {
	h := newHarness(t, configured(`config.vm.hostname = "web"
  config.vm.allow_hosts_modification = false
  config.vm.network "private_network", virtualbox__intnet: true, auto_config: false`))
	h.addBox()
	h.plain = true
	h.up()
	// "guestproperty" is another word; these are what the guest was asked.
	if ran := h.vbox.ran("guest "); len(ran) != 0 {
		t.Errorf("ran %q", ran)
	}
}

func TestProvisionAction(t *testing.T) {
	h := newHarness(t, configured(provisioned))
	h.addBox()
	provision := func() {
		t.Helper()
		if _, err := h.run("provision"); err != nil {
			t.Fatal(err)
		}
	}
	said := func(text string) {
		t.Helper()
		if !strings.Contains(h.ui.Text(), text) {
			t.Errorf("output lacks %q:\n%s", text, h.ui.Text())
		}
	}

	provision()
	said("VM not created. Moving on...")

	id := h.up().ID()
	h.vbox.setState(id, "poweroff")
	provision()
	said("VM is not currently running.")

	h.vbox.setState(id, "running")
	h.provisioning.reboots = true
	mounts := len(h.folders.enabled)
	provision()
	// One run of "up" and one asked for by name, which runs them again.
	if got := modes(h.provisioning.requests); !slices.Equal(got, []core.ProvisionMode{core.ProvisionAuto, core.ProvisionForced}) {
		t.Errorf("modes = %v", got)
	}
	if len(h.folders.enabled) != mounts+1 {
		t.Errorf("the reboot did not set the folders up again")
	}

	refused := errors.New("no such provisioner")
	h.provisioning.checkErr = refused
	if _, err := h.run("provision"); !errors.Is(err, refused) || len(h.provisioning.requests) != 2 {
		t.Errorf("provision = %v after %d runs", err, len(h.provisioning.requests))
	}
}

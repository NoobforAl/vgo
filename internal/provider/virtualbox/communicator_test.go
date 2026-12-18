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

// none is a Vagrantfile of a machine that cannot be reached.
func none(body string) string { return configured("config.vm.communicator = \"none\"\n" + body) }

// guestUntouched fails when anything was asked of the system in the machine.
func (h *harness) guestUntouched() {
	h.t.Helper()
	g := h.guest
	if len(g.detected) != 0 || len(g.logins) != 0 || g.secured != 0 || g.halted != 0 {
		h.t.Errorf("detected %d, logins %d, secured %d, halted %d",
			len(g.detected), len(g.logins), g.secured, g.halted)
	}
	if ran := h.vbox.ran("guest "); len(ran) != 0 {
		h.t.Errorf("ran %q", ran)
	}
	if len(h.folders.enabled) != 0 || len(h.provisioning.requests) != 0 {
		h.t.Errorf("folders enabled %d times, provisioned %d times",
			len(h.folders.enabled), len(h.provisioning.requests))
	}
}

func TestNoneCommunicatorLifecycle(t *testing.T) {
	h := newHarness(t, none(""))
	h.addBox()
	// It would never answer, which must not matter.
	h.guest.unready = true
	id := h.up().ID()
	if h.state(id) != "running" {
		t.Errorf("state = %q", h.state(id))
	}
	h.said("The machine uses the 'none' communicator. vgo has started it, but does not")
	h.said("The synced folder '/vagrant' is not set up")
	if ran := h.vbox.ran("folders "); len(ran) != 0 {
		t.Errorf("ran %q", ran)
	}
	if ran := h.vbox.ran("guestproperty "); len(ran) != 0 {
		t.Errorf("asked for guest additions that had no time to report: %q", ran)
	}

	must(h, "suspend")
	must(h, "resume")
	h.vbox.setState(id, "paused")
	must(h, "resume")
	h.up()
	must(h, "snapshot_save", snapshot("live"))
	must(h, "snapshot_restore", snapshot("live"))
	must(h, "snapshot_delete", snapshot("live"))
	must(h, "provision")
	must(h, "reload")
	if h.state(id) != "running" {
		t.Errorf("state = %q", h.state(id))
	}

	before := len(h.vbox.changes())
	must(h, "halt")
	h.said("vgo cannot ask it to shut\ndown")
	if ran := h.since(before); !slices.Equal(ran, []string{"controlvm " + id + " poweroff"}) {
		t.Errorf("halt ran %q", ran)
	}
	h.up()
	must(h, "destroy")
	h.guestUntouched()
}

func TestNoneCommunicatorRefusesWhatNeedsTheGuest(t *testing.T) {
	for setting, body := range map[string]string{
		`config.vm.provision "shell"`: `config.vm.provision "shell", inline: "true"`,
		"config.vm.hostname":          `config.vm.hostname = "web"`,
		"network on adapter 2":        `config.vm.network "private_network", ip: "192.168.56.10"`,
		"network on adapter 3": `config.vm.network "private_network", ip: "192.168.56.10", auto_config: false
  config.vm.network "private_network", type: "dhcp", virtualbox__intnet: true`,
		`config.vm.synced_folder "/srv"`: `config.vm.synced_folder "data", "/srv"`,
	} {
		t.Run(setting, func(t *testing.T) {
			h := newHarness(t, none(body))
			h.addBox()
			_, err := h.run("up")
			if !errors.Is(err, ErrNeedsCommunicator) || !strings.Contains(err.Error(), setting) {
				t.Errorf("up = %v, want it to name %q", err, setting)
			}
			if ran := h.vbox.changes(); len(ran) != 0 {
				t.Errorf("ran %q", ran)
			}
		})
	}
}

func TestNoneCommunicatorAllowsWhatLeavesTheGuestAlone(t *testing.T) {
	h := newHarness(t, none(`config.vm.provision "shell", inline: "true"
  config.vm.provision "shell", inline: "true", run: "never"
  config.vm.hostname = "web"
  config.vm.allow_hosts_modification = false
  config.vm.network "private_network", virtualbox__intnet: true, auto_config: false
  config.vm.synced_folder "data", "/srv", disabled: true`))
	h.addBox()
	must(h, "up", noProvision)
	if vm := h.only(); vm.state != "running" || vm.nics[2] != "intnet" {
		t.Errorf("machine = %+v", vm)
	}
	h.guestUntouched()

	// Asked for later, the provisioners are refused again.
	for _, name := range []action.Name{"provision", "up"} {
		if _, err := h.run(name); !errors.Is(err, ErrNeedsCommunicator) {
			t.Errorf("%s = %v", name, err)
		}
	}
}

// cloud-init reads its data by itself; only waiting for it needs the guest.
func TestNoneCommunicatorDoesNotWaitForCloudInit(t *testing.T) {
	h := newHarness(t, none(`config.vm.cloud_init content_type: "text/cloud-config", inline: "x"`))
	h.withDisks()
	h.addBox()
	h.up()
	if h.seed() == "" {
		t.Error("the user data was not given to the machine")
	}
	h.said("vgo does not wait for cloud-init either")
	h.guestUntouched()
}

func TestNoneCommunicatorTakesEarlierSharesAway(t *testing.T) {
	h := newHarness(t, project)
	h.folders.shares = []core.Share{{Name: "vagrant", HostPath: h.project}}
	h.addBox()
	h.up()
	if len(h.only().shares) != 1 {
		t.Fatalf("shares = %q", h.only().shares)
	}
	h.write(none(""))
	must(h, "reload")
	if shares := h.only().shares; len(shares) != 0 {
		t.Errorf("shares = %q", shares)
	}
}

func TestOtherCommunicatorsAreRefused(t *testing.T) {
	h := newHarness(t, configured(`config.vm.communicator = "winssh"`))
	h.addBox()
	_, err := h.run("up")
	if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), `"winssh"`) {
		t.Errorf("up = %v", err)
	}
}

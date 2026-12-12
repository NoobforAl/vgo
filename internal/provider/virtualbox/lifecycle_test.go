// SPDX-License-Identifier: MIT

package virtualbox

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
)

// The fake learns to save the state of a machine.
func init() {
	fakeCommands["controlvm"] = func(f *fakeVBox, a []string) (process.Result, bool) {
		vm := f.find(a[1])
		if vm == nil || a[2] != "savestate" {
			return process.Result{}, false
		}
		if vm.state != "running" && vm.state != "paused" {
			return process.Result{ExitCode: 1, Stderr: []byte("VBoxManage: error: Machine is not running\n")}, true
		}
		vm.state = "saved"
		return ok(""), true
	}
}

// since returns what changed VirtualBox after the first n changes. Listing
// snapshots changes nothing.
func (h *harness) since(n int) []string {
	return slices.DeleteFunc(h.vbox.changes()[n:], func(l string) bool {
		return strings.HasSuffix(l, " list --machinereadable")
	})
}

func (h *harness) said(text string) {
	h.t.Helper()
	if !strings.Contains(h.ui.Text(), text) {
		h.t.Errorf("output lacks %q:\n%s", text, h.ui.Text())
	}
}

// upIn brings the machine up and leaves it in the state.
func upIn(t *testing.T, vagrantfile, state string) (h *harness, id string, before int) {
	t.Helper()
	h = newHarness(t, vagrantfile)
	h.addBox()
	id = h.up().ID()
	h.vbox.setState(id, state)
	return h, id, len(h.vbox.changes())
}

func must(h *harness, name action.Name, settings ...func(*action.Run)) {
	h.t.Helper()
	if _, err := h.run(name, settings...); err != nil {
		h.t.Fatalf("%s: %v\n%s", name, err, h.ui.Text())
	}
}

func noProvision(r *action.Run) {
	core.ProvisionKey.Set(r, core.ProvisionRequest{Mode: core.ProvisionDisabled})
}

func TestReloadAppliesTheNewConfiguration(t *testing.T) {
	h, id, before := upIn(t, project, "running")
	h.write(configured(`config.vm.network "forwarded_port", guest: 80, host: 8080
  config.vm.hostname = "web"`))
	must(h, "reload")

	ran := h.since(before)
	// The guest was shut down, then the machine set up and started again.
	if h.guest.halted != 1 {
		t.Errorf("the guest was asked to shut down %d times", h.guest.halted)
	}
	index(t, ran, "startvm "+id)
	if len(h.vbox.ran("guest hostname web")) != 1 {
		t.Error("the new hostname was not set")
	}
	if slices.ContainsFunc(ran, func(l string) bool { return strings.HasPrefix(l, "import ") }) {
		t.Errorf("ran %q", ran)
	}
	vm := h.only()
	if vm.id != id || vm.state != "running" || !slices.Contains(vm.forwards[1], "tcp8080,tcp,,8080,,80") {
		t.Errorf("machine = %+v", vm)
	}
}

func TestReloadFromEveryState(t *testing.T) {
	tests := []struct {
		state string
		force bool
		ran   []string // commands that must run, in order
	}{
		{"running", true, []string{"controlvm ID poweroff", "startvm ID"}},
		{"paused", false, []string{"controlvm ID resume", "startvm ID"}},
		{"saved", false, []string{"discardstate ID", "startvm ID"}},
		{"aborted-saved", false, []string{"discardstate ID", "startvm ID"}},
		{"poweroff", false, []string{"modifyvm ID", "startvm ID"}},
		{"aborted", false, []string{"modifyvm ID", "startvm ID"}},
	}
	for _, tt := range tests {
		t.Run(tt.state, func(t *testing.T) {
			h, id, before := upIn(t, project, tt.state)
			must(h, "reload", forced(tt.force))
			ran := h.since(before)
			last := -1
			for _, want := range tt.ran {
				i := index(t, ran, strings.Replace(want, "ID", id, 1))
				if i <= last {
					t.Errorf("order: %q", ran)
				}
				last = i
			}
			if tt.force && h.guest.halted != 0 {
				t.Error("the guest was asked although the halt was forced")
			}
			if state := h.state(id); state != "running" {
				t.Errorf("state = %q", state)
			}
		})
	}
}

func TestReloadChecksBeforeTheMachineIsStopped(t *testing.T) {
	refused := errors.New("not possible")
	tests := map[string]struct {
		set  func(h *harness)
		want error
	}{
		"unsupported setting": {func(h *harness) {
			h.write(configured(`config.vm.base_address = "10.0.2.20"`))
		}, ErrUnsupported},
		"folders":      {func(h *harness) { h.folders.checkErr = refused }, refused},
		"provisioning": {func(h *harness) { h.provisioning.checkErr = refused }, refused},
		"a hostname nobody can set": {func(h *harness) {
			h.write(configured("config.vm.communicator = \"none\"\n config.vm.hostname = \"web\""))
		}, ErrNeedsCommunicator},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			h, id, before := upIn(t, project, "running")
			tt.set(h)
			if _, err := h.run("reload"); !errors.Is(err, tt.want) {
				t.Fatalf("reload = %v, want %v", err, tt.want)
			}
			if ran := h.since(before); len(ran) != 0 || h.guest.halted != 0 {
				t.Errorf("ran %q, asked the guest %d times", ran, h.guest.halted)
			}
			if state := h.state(id); state != "running" {
				t.Errorf("state = %q", state)
			}
		})
	}
}

func TestSuspend(t *testing.T) {
	tests := []struct {
		state, after, says string
		saves              bool
	}{
		{"running", "saved", "Saving VM state and suspending execution...", true},
		{"saved", "saved", "The VM is already suspended.", false},
		{"poweroff", "poweroff", "so it was not suspended", false},
		{"paused", "paused", "so it was not suspended", false},
	}
	for _, tt := range tests {
		t.Run(tt.state, func(t *testing.T) {
			h, id, before := upIn(t, project, tt.state)
			must(h, "suspend")
			var want []string
			if tt.saves {
				want = []string{"controlvm " + id + " savestate"}
			}
			if ran := h.since(before); !slices.Equal(ran, want) {
				t.Errorf("ran %q, want %q", ran, want)
			}
			if state := h.state(id); state != tt.after {
				t.Errorf("state = %q, want %q", state, tt.after)
			}
			h.said(tt.says)
		})
	}
}

func TestResume(t *testing.T) {
	tests := []struct {
		state string
		ran   string // the command that brings it back
		says  string
	}{
		{"saved", "startvm ID --type headless", "Resuming suspended VM..."},
		{"aborted-saved", "startvm ID --type headless", "Resuming suspended VM..."},
		{"paused", "controlvm ID resume", "Unpausing the VM..."},
		{"running", "", "VM is already running."},
	}
	for _, tt := range tests {
		t.Run(tt.state, func(t *testing.T) {
			h, id, before := upIn(t, configured(provisioned), tt.state)
			runs := len(h.provisioning.requests)
			must(h, "resume")
			var want []string
			if tt.ran != "" {
				want = []string{strings.Replace(tt.ran, "ID", id, 1)}
			}
			// Nothing is set up again.
			if ran := h.since(before); !slices.Equal(ran, want) {
				t.Errorf("ran %q, want %q", ran, want)
			}
			if h.state(id) != "running" || len(h.provisioning.requests) != runs+1 {
				t.Errorf("state %q, provisioned %d times", h.state(id), len(h.provisioning.requests)-runs)
			}
			h.said(tt.says)
		})
	}
}

func TestResumeRefuses(t *testing.T) {
	t.Run("a machine that was not suspended", func(t *testing.T) {
		h, id, before := upIn(t, project, "poweroff")
		if _, err := h.run("resume"); !errors.Is(err, ErrNotSuspended) {
			t.Fatalf("resume = %v", err)
		}
		if ran := h.since(before); len(ran) != 0 || h.state(id) != "poweroff" {
			t.Errorf("ran %q", ran)
		}
	})
	t.Run("provisioners that cannot run", func(t *testing.T) {
		h, id, _ := upIn(t, configured(provisioned), "saved")
		refused := errors.New("no such provisioner")
		h.provisioning.checkErr = refused
		if _, err := h.run("resume"); !errors.Is(err, refused) || h.state(id) != "saved" {
			t.Errorf("resume = %v, state %q", err, h.state(id))
		}
	})
}

func TestSuspendAndResumeWithoutAMachine(t *testing.T) {
	for _, name := range []action.Name{"suspend", "resume", "reload"} {
		h := newHarness(t, project)
		must(h, name)
		h.said("VM not created. Moving on...")
		if ran := h.vbox.changes(); len(ran) != 0 {
			t.Errorf("%s ran %q", name, ran)
		}
	}
}

func TestForwardedPorts(t *testing.T) {
	h := newHarness(t, configured(`config.vm.network "forwarded_port", guest: 80, host: 8080, auto_correct: true`))
	h.addBox()
	list := func() []core.ForwardedPort {
		t.Helper()
		lister, ok := h.machine().Provider().(core.PortLister)
		if !ok {
			t.Fatal("the provider lists no ports")
		}
		got, err := lister.ForwardedPorts(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := list(); len(got) != 0 {
		t.Errorf("without a machine: %v", got)
	}
	h.listening[8080] = true
	h.up()
	// The port that was moved is listed with its new number.
	want := []core.ForwardedPort{{Guest: 80, Host: 2200}, {Guest: 22, Host: 2222}}
	if got := list(); !slices.Equal(got, want) {
		t.Errorf("ports = %v, want %v", got, want)
	}
	must(h, "halt")
	if got := list(); len(got) != 0 {
		t.Errorf("of a halted machine: %v", got)
	}
}

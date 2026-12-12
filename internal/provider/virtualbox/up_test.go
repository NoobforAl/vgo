// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
)

const project = `Vagrant.configure("2") do |config|
  config.vm.box = "test/box"
end
`

func configured(body string) string {
	return "Vagrant.configure(\"2\") do |config|\n  config.vm.box = \"test/box\"\n" + body + "\nend\n"
}

// index returns where the first command with the prefix was run.
func index(t *testing.T, lines []string, prefix string) int {
	t.Helper()
	i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, prefix) })
	if i < 0 {
		t.Fatalf("no command %q in:\n%s", prefix, strings.Join(lines, "\n"))
	}
	return i
}

func boxQuery() box.Query { return box.Query{Name: "test/box", Providers: []string{Name}} }

// ovfPath returns the appliance of the installed box.
func (h *harness) ovfPath() string {
	h.t.Helper()
	found, ok, err := h.boxes.Find(boxQuery())
	if err != nil || !ok {
		h.t.Fatalf("no box: %v", err)
	}
	return filepath.Join(found.Dir, appliance)
}

func TestUpCreatesAMachine(t *testing.T) {
	h := newHarness(t, configured(`
  config.vm.base_mac = "080027284DFB"
  config.vm.network "forwarded_port", guest: 80, host: 8080
  config.vm.provider "virtualbox" do |vb|
    vb.gui = true
    vb.memory = 1024
    vb.customize "pre-import", ["setproperty", "websrvauthlibrary", "null"]
    vb.customize ["modifyvm", :id, "--vram", "64"]
    vb.customize "post-boot", ["controlvm", :id, "resume"]
    vb.customize "post-comm", ["guestproperty", "get", :id, "ready"]
  end`))
	h.addBox()
	m := h.up()

	vm := h.only()
	id := vm.id
	if m.ID() != id || vm.state != "running" {
		t.Errorf("recorded ID %q, machine %+v", m.ID(), vm)
	}
	if !strings.HasPrefix(vm.name, "myproject_default_") {
		t.Errorf("name = %q", vm.name)
	}
	// The SSH rule vgo adds comes after the configured ones.
	want := []string{"tcp8080,tcp,,8080,,80", "ssh,tcp,127.0.0.1,2222,,22"}
	if !slices.Equal(vm.forwards[1], want) {
		t.Errorf("forwards = %q, want %q", vm.forwards[1], want)
	}

	// The order of the steps is what Vagrant promises to customizations.
	lines := h.vbox.changes()
	order := []string{
		"setproperty websrvauthlibrary null",
		"import ",
		"modifyvm " + id + " --macaddress1 080027284DFB",
		"modifyvm " + id + " --name ",
		"modifyvm " + id + " --nic2 none",
		"modifyvm " + id + " --nic1 nat",
		"modifyvm " + id + " --natpf1 ",
		"modifyvm " + id + " --rtcuseutc on",
		"modifyvm " + id + " --vram 64",
		"startvm " + id + " --type gui",
		"controlvm " + id + " resume",
	}
	last := -1
	for _, prefix := range order {
		i := index(t, lines, prefix)
		if i < last {
			t.Errorf("%q ran too early:\n%s", prefix, strings.Join(lines, "\n"))
		}
		last = i
	}
	index(t, lines, "modifyvm "+id+" --memory 1024")

	data, err := m.Data().ReadFile(core.BoxMetaFile)
	if err != nil {
		t.Fatal(err)
	}
	var meta core.BoxMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	if meta != (core.BoxMeta{Name: "test/box", Version: "0", Provider: "virtualbox", Architecture: "amd64"}) {
		t.Errorf("box_meta = %+v", meta)
	}
	if h.guest.secured != 1 || !slices.Equal(h.guest.detected, []string{""}) {
		t.Errorf("secured %d times, detected %q", h.guest.secured, h.guest.detected)
	}
	login := h.guest.logins[0]
	if login.Host != "127.0.0.1" || login.Port != 2222 || login.Username != "vagrant" ||
		!slices.Equal(login.PrivateKeyPaths, []string{"insecure"}) {
		t.Errorf("logged in with %+v", login)
	}
	said := h.ui.Text()
	for _, text := range []string{
		"Importing base box 'test/box'...", "Matching MAC address", "22 (guest) => 2222 (host) (adapter 1)",
		"Booting VM...", "Machine booted and ready!",
	} {
		if !strings.Contains(said, text) {
			t.Errorf("output lacks %q:\n%s", text, said)
		}
	}
}

func TestUpOfARunningMachineChangesNothing(t *testing.T) {
	h := newHarness(t, project)
	h.addBox()
	h.up()
	before := len(h.vbox.changes())
	h.up()
	if after := h.vbox.changes(); len(after) != before {
		t.Errorf("a second up ran %q", after[before:])
	}
	if !strings.Contains(h.ui.Text(), "VM is already running.") {
		t.Errorf("output:\n%s", h.ui.Text())
	}
}

func TestUpResumesAndRestarts(t *testing.T) {
	tests := []struct {
		state string
		ran   string // the command that brings it back
		not   string // one that must not run again
	}{
		{"saved", "startvm ", "modifyvm "},
		{"aborted-saved", "startvm ", "modifyvm "},
		{"paused", "controlvm ", "startvm "},
		{"poweroff", "startvm ", "import "},
		{"aborted", "startvm ", "import "},
	}
	for _, tt := range tests {
		t.Run(tt.state, func(t *testing.T) {
			h := newHarness(t, project)
			h.addBox()
			id := h.up().ID()
			h.vbox.setState(id, tt.state)
			before := len(h.vbox.changes())
			h.up()
			ran := h.vbox.changes()[before:]
			index(t, ran, tt.ran+id)
			if slices.ContainsFunc(ran, func(l string) bool { return strings.HasPrefix(l, tt.not) }) {
				t.Errorf("ran %q", ran)
			}
			if vm := h.only(); vm.state != "running" || vm.id != id {
				t.Errorf("machine = %+v", vm)
			}
		})
	}
}

func TestUpAddsAMissingBox(t *testing.T) {
	h := newHarness(t, project)
	// The Vagrantfile of the box is a layer below that of the project.
	path := h.boxFile(configured(`config.vm.base_mac = "0800270000AA"`), testOVF)
	h.write(configured(`config.vm.box_url = "` + filepath.ToSlash(path) + `"`))
	h.up()

	if _, found, err := h.boxes.Find(boxQuery()); err != nil || !found {
		t.Fatalf("the box was not added: %v", err)
	}
	index(t, h.vbox.changes(), "modifyvm "+h.only().id+" --macaddress1 0800270000AA")
	if !strings.Contains(h.ui.Text(), "Box 'test/box' could not be found. Attempting to find and install...") {
		t.Errorf("output:\n%s", h.ui.Text())
	}
}

func TestUpRefusesWhatAnAddedBoxAsksFor(t *testing.T) {
	h := newHarness(t, project)
	path := h.boxFile(configured(`config.vm.base_address = "10.0.2.20"`), testOVF)
	h.write(configured(`config.vm.box_url = "` + filepath.ToSlash(path) + `"`))
	_, err := h.run("up")
	if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "config.vm.base_address") {
		t.Errorf("up = %v", err)
	}
	if ran := h.vbox.changes(); len(ran) != 0 {
		t.Errorf("ran %q", ran)
	}
}

func TestUpRefusesAWrongChecksum(t *testing.T) {
	h := newHarness(t, project)
	path := h.boxFile("", testOVF)
	h.write(configured(`config.vm.box_url = "` + filepath.ToSlash(path) + `"
  config.vm.box_download_checksum = "` + strings.Repeat("0", 64) + `"
  config.vm.box_download_checksum_type = "sha256"`))
	if _, err := h.run("up"); err == nil {
		t.Fatal("up accepted a box with the wrong checksum")
	}
	if ran := h.vbox.changes(); len(ran) != 0 {
		t.Errorf("ran %q", ran)
	}
}

func TestUpNeedsAnOVF(t *testing.T) {
	h := newHarness(t, project)
	h.write(configured(`config.vm.box_url = "` + filepath.ToSlash(h.boxFile("", "")) + `"`))
	if _, err := h.run("up"); !errors.Is(err, ErrBoxNoOVF) {
		t.Errorf("up = %v, want ErrBoxNoOVF", err)
	}
}

func TestUpRefusesUnsupportedSettings(t *testing.T) {
	for setting, body := range map[string]string{
		"config.vm.base_address":    `config.vm.base_address = "10.0.2.20"`,
		"hostname: true":            `config.vm.network "private_network", ip: "192.168.56.10", hostname: true`,
		"default_route":             `config.vm.network "public_network", use_dhcp_assigned_default_route: true`,
		"with ip6":                  `config.vm.network "public_network", ip6: "fd00::2"`,
		"with alias":                `config.vm.network "private_network", type: "dhcp", alias: "web"`,
		"DHCP and an IPv6 address":  `config.vm.network "private_network", type: "dhcp", ip: "fd00::2"`,
		"config.vm.disk":            `config.vm.disk :disk, size: "10GB", name: "extra"`,
		"config.vm.cloud_init":      `config.vm.cloud_init content_type: "text/cloud-config", inline: "x"`,
		"linked_clone":              "config.vm.provider \"virtualbox\" do |vb|\n vb.linked_clone = true\n end",
		"destroy_unused":            "config.vm.provider \"virtualbox\" do |vb|\n vb.destroy_unused_network_interfaces = true\n end",
		"network_adapter 2 of type": "config.vm.provider \"virtualbox\" do |vb|\n vb.network_adapter 2, \"natnetwork\"\n end",
		"adapter 1 is the NAT":      "config.vm.provider \"virtualbox\" do |vb|\n vb.network_adapter 1, \"bridged\"\n end",
		"the option \"wires\"":      "config.vm.provider \"virtualbox\" do |vb|\n vb.network_adapter 2, \"nat\", wires: 1\n end",
		"forwarded port on adapter": `config.vm.network "forwarded_port", guest: 1, host: 2001, adapter: 2`,
	} {
		t.Run(setting, func(t *testing.T) {
			h := newHarness(t, configured(body))
			h.addBox()
			_, err := h.run("up")
			if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), setting) {
				t.Errorf("up = %v, want it to name %q", err, setting)
			}
			if ran := h.vbox.changes(); len(ran) != 0 {
				t.Errorf("ran %q", ran)
			}
		})
	}
}

func TestUpWithoutProvisioning(t *testing.T) {
	h := newHarness(t, configured(`config.vm.provision "shell", inline: "true"`))
	h.addBox()
	if _, err := h.run("up", func(r *action.Run) { core.ProvisionKey.Set(r, core.ProvisionRequest{Mode: core.ProvisionDisabled}) }); err != nil {
		t.Fatal(err)
	}
}

func TestUpNamesTheMachineAsAsked(t *testing.T) {
	body := "config.vm.provider \"virtualbox\" do |vb|\n vb.name = \"other web\"\n end"
	h := newHarness(t, configured(body))
	h.addBox()
	theirs := h.vbox.add("other web", "poweroff")

	_, err := h.run("up")
	if !errors.Is(err, ErrNameExists) {
		t.Fatalf("up = %v, want ErrNameExists", err)
	}
	// The machine made before the failure is gone, theirs is not.
	if vm := h.only(); vm.id != theirs.id {
		t.Errorf("left over: %+v", vm)
	}
}

func TestUpMovesACollidingPort(t *testing.T) {
	h := newHarness(t, configured(`config.vm.network "forwarded_port", guest: 80, host: 8080, auto_correct: true`))
	h.addBox()
	h.vbox.add("other running", "running", "x,tcp,,2222,,22", "y,tcp,,2200,,80")
	h.vbox.add("other stopped", "poweroff", "z,tcp,,8080,,80")
	h.listening[2201] = true
	m := h.up()

	var ours []string
	for _, vm := range h.vbox.machines() {
		if vm.id == m.ID() {
			ours = vm.forwards[1]
		}
	}
	want := []string{"tcp8080,tcp,,8080,,80", "ssh,tcp,127.0.0.1,2202,,22"}
	if !slices.Equal(ours, want) {
		t.Errorf("forwards = %q, want %q", ours, want)
	}
	if !strings.Contains(h.ui.Text(), "Fixed port collision for 22 => 2222. Now on port 2202.") {
		t.Errorf("output:\n%s", h.ui.Text())
	}
	if info, err := m.Provider().SSHInfo(t.Context()); err != nil || info.Port != 2202 {
		t.Errorf("SSHInfo = %+v, %v", info, err)
	}
}

func TestUpFailsOnAPortItMayNotMove(t *testing.T) {
	h := newHarness(t, configured(`config.vm.network "forwarded_port", guest: 80, host: 8080`))
	h.addBox()
	h.listening[8080] = true
	_, err := h.run("up")
	if !errors.Is(err, ErrPortCollision) || !strings.Contains(err.Error(), "8080") {
		t.Errorf("up = %v", err)
	}
	if left := h.vbox.machines(); len(left) != 0 {
		t.Errorf("left over: %+v", left)
	}
}

func TestUpRemovesWhatItMadeWhenItFails(t *testing.T) {
	tests := []struct {
		name  string
		fail  string
		fault failure
		body  string
		want  error
	}{
		{"import half done", "import " + "", failure{stderr: "VBoxManage: error: disk full", times: -1, after: true},
			"", driver.ErrCommand},
		{"mac address", "modifyvm ", failure{stderr: "VBoxManage: error: bad", times: 3}, "", driver.ErrCommand},
		{"boot", "startvm ", failure{stderr: "VBoxManage: error: no VT-x", times: -1}, "", driver.ErrCommand},
		{"customization", "modifyvm 00000000-0000-0000-0000-000000000002 --vram",
			failure{stderr: "VBoxManage: error: bad vram", times: -1},
			"config.vm.provider \"virtualbox\" do |vb|\n vb.customize [\"modifyvm\", :id, \"--vram\", \"1\"]\n end",
			ErrCustomization},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, configured(tt.body))
			h.addBox()
			theirs := h.vbox.add("other", "running")
			fault := tt.fault
			prefix := tt.fail
			if tt.name == "import half done" {
				// The dry run must work.
				prefix = "import " + h.ovfPath() + " --vsys"
			}
			h.vbox.fail[prefix] = &fault
			m, err := h.run("up")
			if !errors.Is(err, tt.want) {
				t.Fatalf("up = %v, want %v", err, tt.want)
			}
			if vm := h.only(); vm.id != theirs.id || vm.state != "running" {
				t.Errorf("left over: %+v", vm)
			}
			if m.ID() != "" {
				t.Errorf("the ID %q is still recorded", m.ID())
			}
		})
	}
}

func TestUpKeepsTheMachineWhenAsked(t *testing.T) {
	h := newHarness(t, project)
	h.addBox()
	h.vbox.fail["startvm "] = &failure{stderr: "VBoxManage: error: no VT-x", times: -1}
	m, err := h.run("up", flag(core.KeepOnErrorKey))
	if err == nil {
		t.Fatal("up worked")
	}
	if vm := h.only(); m.ID() != vm.id {
		t.Errorf("recorded %q, machine %+v", m.ID(), vm)
	}
}

func TestUpGivesUpWaiting(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		h := newHarness(t, configured(`config.vm.boot_timeout = 1`))
		h.addBox()
		h.guest.unready = true
		if _, err := h.run("up"); !errors.Is(err, ErrBootTimeout) {
			t.Errorf("up = %v, want ErrBootTimeout", err)
		}
		if left := h.vbox.machines(); len(left) != 1 {
			t.Errorf("the machine is needed to see why it did not boot: %+v", left)
		}
	})
	t.Run("the machine stops", func(t *testing.T) {
		h := newHarness(t, project)
		h.addBox()
		h.guest.unready = true
		started := false
		h.vbox.onLine = func(line string) {
			switch {
			case strings.HasPrefix(line, "startvm "):
				started = true
			case started && strings.HasPrefix(line, "showvminfo "):
				for _, vm := range h.vbox.machines() {
					h.vbox.setState(vm.id, "poweroff")
				}
			}
		}
		m := h.machine()
		err := m.Action(t.Context(), "up", func(r *action.Run) { core.KeepOnErrorKey.Set(r, true) })
		if !errors.Is(err, ErrBootBadState) || !strings.Contains(err.Error(), "poweroff") {
			t.Errorf("up = %v, want ErrBootBadState", err)
		}
	})
	t.Run("interrupt", func(t *testing.T) {
		h := newHarness(t, project)
		h.addBox()
		h.guest.unready = true
		h.vbox.onLine = func(line string) {
			if strings.HasPrefix(line, "startvm ") {
				close(h.interrupt)
			}
		}
		if _, err := h.run("up"); !errors.Is(err, action.ErrInterrupted) {
			t.Errorf("up = %v, want ErrInterrupted", err)
		}
		if left := h.vbox.machines(); len(left) != 0 {
			t.Errorf("left over: %+v", left)
		}
	})
}

func TestUpChecksTheDisk(t *testing.T) {
	tests := []struct {
		name    string
		answers []string
		ignore  bool
		creates bool
	}{
		{"refused by default", []string{""}, false, false},
		{"accepted", []string{"y"}, false, true},
		{"ignored", nil, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, project)
			h.addBox()
			// The disk of the box can grow to 10 GiB.
			h.free = 5 << 30
			h.ui.Answers = tt.answers
			_, err := h.run("up", func(r *action.Run) { core.IgnoreDiskSpaceKey.Set(r, tt.ignore) })
			if tt.creates != (err == nil) {
				t.Fatalf("up = %v", err)
			}
			if !tt.creates && (!errors.Is(err, ErrDiskSpace) || len(h.vbox.changes()) != 0) {
				t.Errorf("up = %v, ran %q", err, h.vbox.changes())
			}
			warned := h.ui.Text("warn")
			if !strings.Contains(warned, "about 10.0 GiB needed, 5.0 GiB free") {
				t.Errorf("warnings:\n%s", warned)
			}
		})
	}
}

func TestSSHInfoFollowsTheConfiguration(t *testing.T) {
	h := newHarness(t, project)
	h.addBox()
	m := h.up()

	h.write(configured(`config.ssh.host = "10.1.1.1"
  config.ssh.port = 2022
  config.ssh.username = "admin"
  config.ssh.private_key_path = ["keys/a", "~/b"]`))
	info, err := h.machine().Provider().SSHInfo(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(h.project, "keys/a"), filepath.Join(h.project, "..", "b")}
	if info.Host != "10.1.1.1" || info.Port != 2022 || info.Username != "admin" ||
		!slices.Equal(info.PrivateKeyPaths, want) {
		t.Errorf("SSHInfo = %+v", info)
	}

	h.write(project)
	if err := m.Data().WriteFile("private_key", []byte("key")); err != nil {
		t.Fatal(err)
	}
	info, err = h.machine().Provider().SSHInfo(t.Context())
	if err != nil || !slices.Equal(info.PrivateKeyPaths, []string{filepath.Join(m.Data().Dir(), "private_key")}) {
		t.Errorf("SSHInfo = %+v, %v", info, err)
	}

	h.vbox.setState(m.ID(), "poweroff")
	if info, err := h.machine().Provider().SSHInfo(context.Background()); info != nil || err != nil {
		t.Errorf("SSHInfo of a machine that is off = %+v, %v", info, err)
	}
}

func TestState(t *testing.T) {
	h := newHarness(t, project)
	h.addBox()
	state := func() core.State {
		t.Helper()
		s, err := h.machine().Provider().State(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := state(); s.ID != core.StateNotCreated || s.Short != "not created" {
		t.Errorf("state = %+v", s)
	}
	id := h.up().ID()
	for _, vbox := range []string{"running", "poweroff", "saved", "teleporting"} {
		h.vbox.setState(id, vbox)
		if s := state(); string(s.ID) != vbox || s.Short != vbox || s.Long == "" {
			t.Errorf("state = %+v, want %s", s, vbox)
		}
	}
	// A VirtualBox that fails is not a machine that is gone.
	h.vbox.fail["showvminfo "] = &failure{stderr: "VBoxManage: error: busy", times: -1}
	m := h.machine
	if _, err := m().Provider().State(t.Context()); !errors.Is(err, driver.ErrCommand) {
		t.Errorf("State = %v, want the VBoxManage error", err)
	}
}

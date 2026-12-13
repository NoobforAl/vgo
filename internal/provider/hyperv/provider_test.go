// SPDX-License-Identifier: MIT

package hyperv

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/syncedfolder"
)

func wantNotes(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("Hyper-V and the guest saw\n  %q\nwant\n  %q", got, want)
	}
}

func TestUpHaltUpDestroy(t *testing.T) {
	h := newHarness(t, vagrantfile(`  config.vm.hostname = "web"`))
	h.addBox(defaultBox())

	m := h.do("up")
	wantNotes(t, h.host.took(), "configure", "folders prepare", "start", "secure",
		"guest hostname web", "folders enable", "provision")
	vm := h.only()
	if m.ID() != vm.id || vm.state != "Running" {
		t.Errorf("ID %q, machine %+v", m.ID(), vm)
	}
	if vm.switchID != defaultSwitchID {
		t.Errorf("connected to %q, want the Default Switch", vm.switchID)
	}
	if !strings.HasPrefix(vm.name, "myproject_default_1700000000") {
		t.Errorf("name %q", vm.name)
	}
	login := h.guest.logins[0]
	if login.Host != "172.20.0.7" || login.Port != 22 || login.Username != "vagrant" ||
		!slices.Equal(login.PrivateKeyPaths, []string{"insecure"}) {
		t.Errorf("logged in with %+v", login)
	}
	in := vm.configured[0]
	if in.Memory != 0 || in.Processors != 0 || in.VLAN != 0 || in.MAC != "" || !in.Checkpoints ||
		in.AutomaticCheckpoints || in.AutoStartAction != "Nothing" || in.AutoStopAction != "ShutDown" {
		t.Errorf("configured %+v", in)
	}
	disk := filepath.Join(m.Data().Dir(), boxDisksDir, "disk 1.vhdx")
	if _, err := os.Stat(disk); err != nil {
		t.Error(err)
	}
	var meta core.BoxMeta
	data, err := m.Data().ReadFile(core.BoxMetaFile)
	if err != nil || json.Unmarshal(data, &meta) != nil || meta.Name != "test/box" || meta.Provider != Name {
		t.Errorf("box record %q %+v %v", data, meta, err)
	}

	h.do("up")
	if !strings.Contains(h.ui.Text(), "VM is already running.") {
		t.Error("a second up did not say that the machine runs")
	}
	h.host.took()

	h.do("halt")
	wantNotes(t, h.host.took(), "guest halt")
	if vm.state != "Off" {
		t.Errorf("state after halt: %s", vm.state)
	}

	switches := len(h.host.ran(scriptSwitches))
	h.do("up")
	if got := len(h.host.ran(scriptSwitches)); got != switches {
		t.Error("a machine that was set up had a switch chosen again")
	}
	if again := vm.configured[1]; again.Switch != "" || again.Name != "" {
		t.Errorf("the second boot changed the switch or the name: %+v", again)
	}

	m = h.do("destroy", func(r *action.Run) { core.ForceHaltKey.Set(r, true) })
	h.none()
	if m.ID() != "" {
		t.Error("the ID was kept")
	}
	if _, err := os.Stat(disk); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the disk is still there: %v", err)
	}
	h.do("destroy")
	if !strings.Contains(h.ui.Text(), "VM not created. Moving on...") {
		t.Error("destroy without a machine did not say so")
	}
}

func TestSettingsReachHyperV(t *testing.T) {
	h := newHarness(t, vagrantfile(
		`  config.vm.network "public_network", bridge: "OUTSIDE"`,
		`  config.vm.provider "hyperv" do |v|`,
		`    v.memory = 2048`,
		`    v.maxmemory = 4096`,
		`    v.cpus = 3`,
		`    v.vmname = "named"`,
		`    v.vlan_id = 7`,
		`    v.mac = "00:15:5d:01:02:0a"`,
		`    v.enable_checkpoints = false`,
		`    v.vm_integration_services = {guest_service_interface: true, "Custom Service" => false}`,
		`  end`,
	))
	h.addBox(defaultBox())
	h.do("up")
	in := h.only().configured[0]
	if in.Memory != 2048 || in.MaxMemory != 4096 || in.Processors != 3 || in.Name != "named" || in.VLAN != 7 ||
		in.MAC != "00155D01020A" || in.Checkpoints || in.Switch != otherSwitch.ID {
		t.Errorf("configured %+v", in)
	}
	want := []serviceInput{
		{Name: "Custom Service", Enable: false},
		{Name: "guest_service_interface", ID: integrationServiceIDs["guest_service_interface"], Enable: true},
	}
	if !slices.Equal(in.Services, want) {
		t.Errorf("services %+v", in.Services)
	}
}

func TestLinkedCloneReachesImport(t *testing.T) {
	h := newHarness(t, vagrantfile(`  config.vm.provider("hyperv") { |v| v.linked_clone = true }`))
	h.addBox(defaultBox())
	h.do("up")
	if got := h.host.ran(scriptImport)[0].in["linkedClone"]; got != true {
		t.Errorf("linkedClone = %v", got)
	}
}

func TestUpRefusesBeforeCreating(t *testing.T) {
	for name, tt := range map[string]struct {
		vagrantfile string
		prepare     func(*harness)
		want        error
		text        string
	}{
		"no switch": {basic, func(h *harness) { h.host.switches = nil }, ErrNoSwitches, "does\nnot create switches"},
		"unknown bridge": {
			vagrantfile(`  config.vm.network "public_network", bridge: "none such"`),
			nil, ErrSwitch, "Default Switch",
		},
		"a disk": {
			vagrantfile(`  config.vm.disk :disk, size: "1GB", name: "extra"`),
			nil, ErrUnsupported, "config.vm.disk",
		},
		"base_address": {
			vagrantfile(`  config.vm.base_address = "10.0.0.2"`), nil, ErrUnsupported, "base_address",
		},
		"a declared folder that nothing can set up": {
			vagrantfile(`  config.vm.synced_folder "data", "/data"`), func(h *harness) { h.folders.noType = true },
			syncedfolder.ErrNoDefaultType, "does not implement SMB",
		},
		"too little disk":      {basic, func(h *harness) { h.free = 1 }, ErrDiskSpace, "--ignore-disk-space"},
		"no access for SYSTEM": {basic, func(h *harness) { h.host.noAccess = true }, ErrSystemAccess, "SYSTEM"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tt.vagrantfile)
			h.addBox(defaultBox())
			if err := os.MkdirAll(filepath.Join(h.project, "data"), 0o750); err != nil {
				t.Fatal(err)
			}
			if tt.prepare != nil {
				tt.prepare(h)
			}
			h.ui.Answers = []string{"n"}
			_, err := h.run("up")
			if !errors.Is(err, tt.want) {
				t.Fatalf("up: %v, want %v", err, tt.want)
			}
			if !strings.Contains(err.Error(), tt.text) {
				t.Errorf("the message lacks %q:\n%s", tt.text, err)
			}
			h.none()
			if len(h.host.ran(scriptImport)) != 0 {
				t.Error("something was imported")
			}
		})
	}
}

func TestBoxRefused(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(map[string]string)
		text   string
	}{
		"old format": {func(f map[string]string) {
			delete(f, "Virtual Machines/ABCD.vmcx")
			f["Virtual Machines/ABCD.xml"] = "old"
		}, "XML format"},
		"no machine":  {func(f map[string]string) { delete(f, "Virtual Machines/ABCD.vmcx") }, "no .vmcx"},
		"no disk":     {func(f map[string]string) { delete(f, "Virtual Hard Disks/disk 1.vhdx") }, "no disk"},
		"two":         {func(f map[string]string) { f["Virtual Machines/EF.vmcx"] = "x" }, "several machines"},
		"checkpoints": {func(f map[string]string) { f["Snapshots/1.vmcx"] = "x" }, "checkpoints"},
		"brackets":    {func(f map[string]string) { f["Virtual Hard Disks/a[1].vhdx"] = "x" }, "bracket"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, basic)
			files := defaultBox()
			tt.change(files)
			h.addBox(files)
			_, err := h.run("up")
			if !errors.Is(err, ErrBoxInvalid) || !strings.Contains(err.Error(), tt.text) {
				t.Fatalf("up: %v, want a refusal about %q", err, tt.text)
			}
			if len(h.host.ran(scriptImport)) != 0 {
				t.Error("something was imported")
			}
		})
	}
}

func TestFailedImportIsCleanedUp(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	h.host.halfImport = true
	m, err := h.run("up")
	if !errors.Is(err, ErrPowerShell) || !strings.Contains(err.Error(), "the import broke off") {
		t.Fatalf("up: %v", err)
	}
	h.none()
	for _, name := range machineDirs {
		if _, err := os.Stat(filepath.Join(m.Data().Dir(), name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%q was left: %v", name, err)
		}
	}
}

func TestLeftoverFilesAreNotTouched(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	data := h.machine().Data()
	if err := data.WriteFile("note", nil); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(data.Dir(), boxDisksDir, "precious.vhdx")
	if err := os.MkdirAll(filepath.Dir(kept), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.run("up"); !errors.Is(err, ErrLeftover) {
		t.Fatalf("up: %v", err)
	}
	if data, err := os.ReadFile(kept); err != nil || string(data) != "data" {
		t.Errorf("the file was changed: %q %v", data, err)
	}
}

func TestMachineThatNeverStartedIsRemoved(t *testing.T) {
	for _, broken := range []string{scriptConfigure, scriptPower + " " + powerStart} {
		t.Run(broken, func(t *testing.T) {
			h := newHarness(t, basic)
			h.addBox(defaultBox())
			h.host.fail[broken] = "boom"
			m, err := h.run("up")
			if !errors.Is(err, ErrPowerShell) || !strings.Contains(err.Error(), "boom") {
				t.Fatalf("up: %v", err)
			}
			h.none()
			if m.ID() != "" {
				t.Error("the ID was kept")
			}
		})
	}
}

func TestIPTimeoutKeepsTheMachine(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	h.host.noAddress = true
	start := h.now()
	_, err := h.run("up")
	if !errors.Is(err, ErrIPTimeout) || !strings.Contains(err.Error(), "within 120 seconds") {
		t.Fatalf("up: %v", err)
	}
	if waited := h.now().Sub(start).Seconds(); waited < 120 || waited > 200 {
		t.Errorf("waited %v seconds", waited)
	}
	if vm := h.only(); vm.state != "Running" {
		t.Errorf("state %s", vm.state)
	}
}

func TestBootTimeoutAndBadState(t *testing.T) {
	h := newHarness(t, vagrantfile(`  config.vm.boot_timeout = 1`))
	h.addBox(defaultBox())
	h.guest.unready = true
	if _, err := h.run("up"); !errors.Is(err, ErrBootTimeout) {
		t.Fatalf("up: %v", err)
	}
	h.only()
}

func TestLifecycle(t *testing.T) {
	h := newHarness(t, vagrantfile(`  config.vm.provision "shell", inline: "true"`))
	h.addBox(defaultBox())
	h.do("up")
	vm := h.only()
	h.host.took()

	h.do("suspend")
	wantNotes(t, h.host.took(), "save")
	h.do("suspend")
	wantNotes(t, h.host.took())
	h.do("resume")
	wantNotes(t, h.host.took(), "start", "secure", "provision")
	h.do("suspend")
	h.host.took()
	h.do("up")
	wantNotes(t, h.host.took(), "start", "secure", "provision")

	vm.state = "Paused"
	h.do("resume")
	wantNotes(t, h.host.took(), "resume", "provision")
	vm.state = "Paused"
	h.do("up")
	wantNotes(t, h.host.took(), "resume", "provision")

	h.provisioning.requests = nil
	h.do("provision")
	if len(h.provisioning.requests) != 1 || h.provisioning.requests[0].Mode != core.ProvisionForced {
		t.Errorf("requests %+v", h.provisioning.requests)
	}
	h.host.took()

	h.do("reload")
	wantNotes(t, h.host.took(), "guest halt", "configure", "folders prepare", "start", "secure",
		"folders enable", "provision")

	h.do("halt")
	h.host.took()
	if _, err := h.run("resume"); !errors.Is(err, ErrNotSuspended) {
		t.Errorf("resume of a machine that is off: %v", err)
	}
	h.do("provision")
	wantNotes(t, h.host.took())

	vm.state = "Saved"
	h.do("halt")
	wantNotes(t, h.host.took(), "discard_saved")

	vm.state = "Paused"
	h.do("halt")
	wantNotes(t, h.host.took(), "resume", "guest halt")

	vm.state = "Saving"
	if _, err := h.run("up"); !errors.Is(err, ErrBusy) {
		t.Errorf("up of a machine that is saving: %v", err)
	}
}

func TestSnapshots(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	if _, err := h.run("snapshot_restore", snapshot(core.SnapshotRequest{Name: "a"})); !errors.Is(err, ErrNoMachine) {
		t.Errorf("restore without a machine: %v", err)
	}
	h.do("up")
	vm := h.only()
	for _, name := range []string{"first", "second"} {
		h.do("snapshot_save", snapshot(core.SnapshotRequest{Name: name}))
	}
	m := h.machine()
	provider, err := Descriptor(h.options()).New(m)
	if err != nil {
		t.Fatal(err)
	}
	names, err := provider.(core.Snapshotter).Snapshots(t.Context())
	if err != nil || !slices.Equal(names, []string{"first", "second"}) {
		t.Errorf("snapshots %q %v", names, err)
	}
	h.host.took()

	for _, name := range []string{"snapshot_restore", "snapshot_delete"} {
		_, err := h.run(action.Name(name), snapshot(core.SnapshotRequest{Name: "missing"}))
		if !errors.Is(err, ErrSnapshotNotFound) {
			t.Errorf("%s of a missing snapshot: %v", name, err)
		}
	}
	if vm.state != "Running" {
		t.Fatalf("a missing snapshot turned the machine off: %s", vm.state)
	}
	h.host.took()

	h.do("snapshot_restore", snapshot(core.SnapshotRequest{Name: "second", Delete: true}))
	wantNotes(t, h.host.took(), "turn_off", "snapshot restore", "snapshot delete",
		"configure", "folders prepare", "start", "secure", "folders enable", "provision")

	h.do("snapshot_restore", snapshot(core.SnapshotRequest{Name: "first", NoStart: true}))
	if vm.state != "Off" || !slices.Equal(vm.snapshots, []string{"first"}) {
		t.Errorf("after restore: %s %q", vm.state, vm.snapshots)
	}
	h.do("snapshot_delete", snapshot(core.SnapshotRequest{Name: "first"}))
	if len(vm.snapshots) != 0 {
		t.Errorf("snapshots left: %q", vm.snapshots)
	}
}

func TestPackageIsRefused(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	h.do("up")
	h.host.took()
	_, err := h.run("package")
	if !errors.Is(err, ErrPackage) || !strings.Contains(err.Error(), "Export-VM") {
		t.Fatalf("package: %v", err)
	}
	wantNotes(t, h.host.took())
	if Descriptor(Options{}).PackageBase != nil {
		t.Error("package --base is offered")
	}
}

func TestIgnoredSettingsAreSaid(t *testing.T) {
	h := newHarness(t, vagrantfile(
		`  config.vm.network "forwarded_port", guest: 80, host: 8080`,
		`  config.vm.network "private_network", ip: "192.168.56.10"`,
		`  config.vm.network "public_network"`,
		`  config.vm.network "public_network", bridge: "outside"`,
		`  config.vm.base_mac = "080027123456"`,
	))
	h.addBox(defaultBox())
	h.do("up")
	warnings := h.ui.Text("warn")
	for _, want := range []string{"guest 80 to host 8080", "private network", "base_mac", "names no switch", "further public networks"} {
		if !strings.Contains(warnings, want) {
			t.Errorf("no warning about %q in:\n%s", want, warnings)
		}
	}
	if strings.Contains(warnings, "guest 22") {
		t.Errorf("the port vgo adds by itself is warned about:\n%s", warnings)
	}
}

func TestBoxIsAddedByUp(t *testing.T) {
	h := newHarness(t, basic)
	path := filepath.ToSlash(h.boxFile(defaultBox()))
	h.write(vagrantfile(`  config.vm.box_url = "file://` + "/" + strings.TrimPrefix(path, "/") + `"`))
	h.do("up")
	h.only()
}

func TestKeepOnError(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	h.host.fail[scriptConfigure] = "boom"
	if _, err := h.run("up", func(r *action.Run) { core.KeepOnErrorKey.Set(r, true) }); err == nil {
		t.Fatal("up did not fail")
	}
	vm := h.only()
	// The next run finishes setting it up, switch and name included.
	delete(h.host.fail, scriptConfigure)
	h.do("up")
	if vm.switchID != defaultSwitchID || vm.name == "from the box" {
		t.Errorf("switch %q, name %q", vm.switchID, vm.name)
	}
}

func TestDefaultFolderOnlyWarns(t *testing.T) {
	h := newHarness(t, vagrantfile(
		`  config.vm.synced_folder "data", "/data", type: "rsync"`,
		`  config.vm.provision "shell", inline: "true"`,
	))
	h.addBox(defaultBox())
	h.folders.noType = true
	h.do("up")
	if !slices.Equal(h.folders.enabled, []string{"/data"}) {
		t.Errorf("folders set up: %q", h.folders.enabled)
	}
	if warnings := h.ui.Text("warn"); !strings.Contains(warnings, "not shared as /vagrant") {
		t.Errorf("no warning:\n%s", warnings)
	}

	// With rsync on the computer, the folder of the project is set up too.
	h.folders.noType, h.folders.enabled = false, nil
	h.do("reload")
	if !slices.Equal(h.folders.enabled, []string{"/data", "/vagrant"}) {
		t.Errorf("folders set up: %q", h.folders.enabled)
	}
}

func TestShortDiskSpaceAsks(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	h.host.diskBytes = 2 << 40
	h.free = 1 << 30
	h.ui.Answers = []string{"y"}
	h.do("up")
	if warnings := h.ui.Text("warn"); !strings.Contains(warnings, "about 2048.0 GiB needed, 1.0 GiB free") {
		t.Errorf("warnings:\n%s", warnings)
	}
	h.do("destroy", func(r *action.Run) { core.ForceHaltKey.Set(r, true) })
	h.do("up", func(r *action.Run) { core.IgnoreDiskSpaceKey.Set(r, true) })
	h.only()
}

func TestImportSaysWhatItTookOut(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	h.host.removed = []string{"a serial port pipe"}
	h.do("up")
	if !strings.Contains(h.ui.Text("warn"), "a serial port pipe") {
		t.Error("nothing was said")
	}
}

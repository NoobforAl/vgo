package libvirt

import (
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/syncedfolder"
)

func wantNotes(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("libvirt and the guest saw\n  %q\nwant\n  %q", got, want)
	}
}

// only returns the one machine and its description.
func (h *harness) only() (*fakeDomain, domain) {
	h.t.Helper()
	h.host.mu.Lock()
	defer h.host.mu.Unlock()
	if len(h.host.domains) != 1 {
		h.t.Fatalf("libvirt has %d machines, want 1", len(h.host.domains))
	}
	var d domain
	if err := xml.Unmarshal([]byte(h.host.domains[0].text), &d); err != nil {
		h.t.Fatal(err)
	}
	return h.host.domains[0], d
}

// nothing checks that libvirt has nothing left that vgo made.
func (h *harness) nothing() {
	h.t.Helper()
	h.host.mu.Lock()
	defer h.host.mu.Unlock()
	if len(h.host.domains) != 0 || len(h.host.networks) != 0 || len(h.host.volumes) != 0 {
		h.t.Errorf("left over: %d machines, %d networks, volumes %v", len(h.host.domains), len(h.host.networks), h.host.volumes)
	}
	files, err := os.ReadDir(filepath.Join(h.home.Dir(), stateDir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		h.t.Fatal(err)
	}
	for _, f := range files {
		if f.Name() != homeFile {
			h.t.Errorf("left over in the home: %s", f.Name())
		}
	}
}

func TestUpHaltUpDestroy(t *testing.T) {
	h := newHarness(t, vagrantfile(`  config.vm.hostname = "web"`))
	h.addBox(defaultBox())

	m := h.do("up")
	wantNotes(t, h.host.took(), "define", "folders prepare", "start", "secure",
		"guest hostname web", "folders enable", "provision")
	vm, d := h.only()
	if m.ID() != vm.uuid || vm.state != "running" {
		t.Errorf("ID %q, machine %+v", m.ID(), vm)
	}
	if !strings.HasPrefix(vm.name, "vgo_myproject_default_") {
		t.Errorf("name %q", vm.name)
	}
	if d.Type != "kvm" || d.Memory != (quantity{"MiB", 512}) || d.VCPU != 1 || d.CPU == nil || d.CPU.Mode != "host-model" {
		t.Errorf("machine %+v", d)
	}
	if len(d.Devices.Disks) != 1 || d.Devices.Disks[0].Target.Dev != "vda" || d.Devices.Disks[0].Target.Bus != "virtio" {
		t.Errorf("disks %+v", d.Devices.Disks)
	}
	login := h.guest.logins[0]
	if login.Host != "192.168.130.7" || login.Port != 22 || login.Username != "vagrant" ||
		!slices.Equal(login.PrivateKeyPaths, []string{"insecure"}) {
		t.Errorf("logged in with %+v", login)
	}
	// The disk of the machine is on top of a copy of the disk of the box.
	if len(h.host.volumes) != 2 || len(h.host.content) != 1 {
		t.Fatalf("volumes %v", h.host.volumes)
	}
	for at, v := range h.host.volumes {
		if own := strings.HasPrefix(at, "default/"+diskPrefix(m.ID())); own != (v.Backing != nil) {
			t.Errorf("volume %s: backing %+v", at, v.Backing)
		}
		if v.Backing == nil && (h.host.content[at] != defaultBox()["box.img"] || v.Target.Permissions.Mode != "0444") {
			t.Errorf("the box volume %s is not the read-only disk of the box", at)
		}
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
	// As after this computer was started again.
	h.host.networks[0].active = false
	h.do("up")
	if vm.state != "running" {
		t.Errorf("state after the second up: %s", vm.state)
	}

	m = h.do("destroy", func(r *action.Run) { core.ForceHaltKey.Set(r, true) })
	h.nothing()
	if m.ID() != "" {
		t.Error("the ID was kept")
	}
	h.do("destroy")
	if !strings.Contains(h.ui.Text(), "VM not created. Moving on...") {
		t.Error("destroy without a machine did not say so")
	}
}

func TestSettingsReachLibvirt(t *testing.T) {
	h := newHarness(t, vagrantfile(
		`  config.vm.network "private_network", ip: "10.1.2.3", netmask: "255.255.0.0", mac: "52:54:00:aa:bb:cc"`,
		`  config.vm.network "private_network", type: "dhcp"`,
		`  config.vm.provider "libvirt" do |v|`,
		`    v.driver = "qemu"`,
		`    v.memory = 1024`,
		`    v.cpus = 3`,
		`    v.machine_type = "q35"`,
		`    v.cpu_mode = "maximum"`,
		`    v.storage_pool_name = "other"`,
		`    v.disk_bus = "scsi"`,
		`    v.nic_model_type = "e1000"`,
		`  end`,
	))
	h.addBox(map[string]string{
		"metadata.json": `{"provider":"libvirt","disks":[{"path":"a.qcow2","format":"qcow2"},{"path":"b.qcow2"}]}`,
		"a.qcow2":       qcow(1 << 30), "b.qcow2": qcow(2 << 30),
	})
	h.host.noKVM = true // which the driver "qemu" does not need
	m := h.do("up")
	_, d := h.only()
	if d.Type != "qemu" || d.Memory.Value != 1024 || d.VCPU != 3 || d.OS.Type.Machine != "q35" || d.CPU.Mode != "maximum" {
		t.Errorf("machine %+v", d)
	}
	if len(d.Devices.Disks) != 2 || d.Devices.Disks[1].Target.Dev != "sdb" || len(d.Devices.Controllers) != 1 {
		t.Errorf("disks %+v", d.Devices.Disks)
	}
	if len(d.Devices.Interfaces) != 3 || d.Devices.Interfaces[1].MAC.Address != "52:54:00:aa:bb:cc" || d.Devices.Interfaces[2].Model.Type != "e1000" {
		t.Errorf("adapters %+v", d.Devices.Interfaces)
	}
	for at := range h.host.volumes {
		if !strings.HasPrefix(at, "other/") {
			t.Errorf("volume %s is not in the pool", at)
		}
	}
	want := []core.GuestNetwork{
		{Interface: 1, MAC: "525400aabbcc", IP: "10.1.2.3", Netmask: "255.255.0.0", AutoConfig: true},
		{Interface: 2, MAC: macOf(m.ID(), 2), DHCP: true, AutoConfig: true},
	}
	if !slices.Equal(h.guest.networks, want) {
		t.Errorf("the guest was to set up %+v", h.guest.networks)
	}
	var modes []string
	for _, n := range h.host.networks {
		var x network
		if err := xml.Unmarshal([]byte(n.text), &x); err != nil {
			t.Fatal(err)
		}
		mode := "isolated"
		if x.Forward != nil {
			mode = x.Forward.Mode
		}
		modes = append(modes, mode+" "+x.IPs[0].Address+" "+x.IPs[0].Netmask)
	}
	if want := []string{"nat 192.168.130.1 255.255.255.0", "isolated 10.1.0.1 255.255.0.0", "isolated 192.168.56.1 255.255.255.0"}; !slices.Equal(modes, want) {
		t.Errorf("networks %q, want %q", modes, want)
	}

	// A network that is not asked for any more goes with the next boot.
	h.write(vagrantfile(`  config.vm.provider("libvirt") { |v| v.driver = "qemu" }`))
	h.do("reload")
	if len(h.host.networks) != 1 {
		t.Errorf("%d networks after reload, want 1", len(h.host.networks))
	}
	if !strings.Contains(h.ui.Text(), "only count when a machine is made") {
		t.Error("the change of the pool was ignored without a word")
	}
	h.do("destroy")
	h.nothing()
}

func TestMachinesShareNetworkAndBox(t *testing.T) {
	h := newHarness(t, vagrantfile(
		`  config.vm.define("a") { |c| c.vm.network "private_network", ip: "10.9.0.10" }`,
		`  config.vm.define("b") { |c| c.vm.network "private_network", ip: "10.9.0.11" }`,
	))
	h.addBox(defaultBox())
	for _, h.name = range []string{"a", "b"} {
		h.do("up")
	}
	if len(h.host.networks) != 2 || len(h.host.content) != 1 || len(h.host.volumes) != 3 {
		t.Errorf("%d networks, %d copies of the box, %d volumes", len(h.host.networks), len(h.host.content), len(h.host.volumes))
	}
	h.do("destroy")
	if len(h.host.networks) != 2 || len(h.host.content) != 1 || len(h.host.volumes) != 2 {
		t.Errorf("destroying b took what a needs: %d networks, volumes %v", len(h.host.networks), h.host.volumes)
	}
	h.name = "a"
	h.do("destroy")
	h.nothing()
}

func foreignNetwork(name, address, netmask string, ranges ...dhcpRange) *fakeNetwork {
	n := network{Name: name, UUID: "x", IPs: []netIP{{Address: address, Netmask: netmask}}}
	if len(ranges) > 0 {
		n.IPs[0].DHCP = &dhcp{Ranges: ranges}
	}
	data, _ := xml.Marshal(n)
	return &fakeNetwork{name: name, text: string(data), active: true}
}

func TestForeignNetworksAreUsedButNeverChanged(t *testing.T) {
	private := `  config.vm.network "private_network", ip: "10.9.0.10"`
	h := newHarness(t, vagrantfile(private))
	h.addBox(defaultBox())
	mine := foreignNetwork("lab", "10.9.0.1", "255.255.255.0")
	other := foreignNetwork("default", "192.168.130.1", "255.255.255.0", dhcpRange{"192.168.130.2", "192.168.130.9"})
	h.host.networks = []*fakeNetwork{mine, other}
	h.do("up")
	_, d := h.only()
	if got := d.Devices.Interfaces[1].Source.Network; got != "lab" {
		t.Errorf("attached to %q", got)
	}
	if len(h.host.networks) != 3 || !strings.Contains(h.host.networks[2].text, "192.168.131.1") {
		t.Error("the management network is not beside the ones that are there")
	}
	h.do("destroy")
	if !slices.Equal(h.host.networks, []*fakeNetwork{mine, other}) || !mine.active {
		t.Error("a network vgo did not make was changed")
	}

	mine.active = false
	if _, err := h.run("up"); !errors.Is(err, ErrNetworkInactive) {
		t.Errorf("up with an inactive network: %v", err)
	}
	if mine.active || len(h.host.networks) != 2 || len(h.host.volumes) != 0 {
		t.Error("the failed up left something or started the network")
	}
}

func TestNetworkCollisions(t *testing.T) {
	h := newHarness(t, vagrantfile(`  config.vm.network "private_network", ip: "10.9.0.10"`))
	h.addBox(defaultBox())
	h.subnets = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	if _, err := h.run("up"); !errors.Is(err, ErrNetworkCollision) {
		t.Errorf("a network of this computer: %v", err)
	}
	h.nothing()
	h.subnets = nil
	h.host.networks = []*fakeNetwork{foreignNetwork("big", "10.9.0.1", "255.255.0.0")}
	if _, err := h.run("up"); !errors.Is(err, ErrNetworkCollision) || !strings.Contains(err.Error(), "'big'") {
		t.Errorf("a network of libvirt: %v", err)
	}
}

func TestUpRefusesBeforeCreating(t *testing.T) {
	provider := func(line string) string {
		return vagrantfile(`  config.vm.provider("libvirt") { |v| ` + line + ` }`)
	}
	for name, tt := range map[string]struct {
		vagrantfile string
		prepare     func(*harness)
		want        error
		text        string
	}{
		"no KVM":           {basic, func(h *harness) { h.host.noKVM = true }, ErrNoKVM, `libvirt.driver = "qemu"`},
		"no pool":          {basic, func(h *harness) { h.host.noPool = true }, ErrPool, "pool-define-as"},
		"no such pool":     {provider(`v.storage_pool_name = "none"`), nil, ErrPool, "'none'"},
		"inactive pool":    {basic, func(h *harness) { h.host.stopped = true }, ErrPool, "not active"},
		"no libvirt":       {basic, func(h *harness) { h.host.fail["uri"] = "connection refused" }, ErrNoConnection, "systemctl"},
		"no right":         {basic, func(h *harness) { h.host.fail["uri"] = "Permission denied" }, ErrNotAllowed, "usermod"},
		"too little disk":  {basic, func(h *harness) { h.host.free = 1 }, ErrDiskSpace, "--ignore-disk-space"},
		"a disk":           {vagrantfile(`  config.vm.disk :disk, size: "1GB", name: "extra"`), nil, ErrUnsupported, "config.vm.disk"},
		"a forwarded port": {vagrantfile(`  config.vm.network "forwarded_port", guest: 80, host: 8080`), nil, ErrUnsupported, "guest 80"},
		"a public network": {vagrantfile(`  config.vm.network "public_network"`), nil, ErrUnsupported, "public_network"},
		"a libvirt option": {
			vagrantfile(`  config.vm.network "private_network", ip: "10.9.0.10", libvirt__forward_mode: "nat"`),
			nil, ErrUnsupported, "libvirt__forward_mode",
		},
		"the address of the host": {
			vagrantfile(`  config.vm.network "private_network", ip: "10.9.0.1"`), nil, ErrNetworkInvalid, "belongs to this computer",
		},
		"a declared folder that nothing can set up": {
			vagrantfile(`  config.vm.synced_folder "data", "/data"`), func(h *harness) { h.folders.noType = true },
			syncedfolder.ErrNoDefaultType, "rsync",
		},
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
			h.nothing()
			for _, c := range h.host.calls {
				if strings.Contains(c, "define") || strings.HasPrefix(c, "vol-create") {
					t.Errorf("something was made: %s", c)
				}
			}
		})
	}
}

func TestBoxRefused(t *testing.T) {
	disk := func(change func([]byte)) func(map[string]string) {
		return func(f map[string]string) { f["box.img"] = qcow(capacity, change) }
	}
	metadata := func(text string) func(map[string]string) {
		return func(f map[string]string) { f["metadata.json"] = text }
	}
	for name, tt := range map[string]struct {
		change func(map[string]string)
		text   string
	}{
		"no disk":       {func(f map[string]string) { delete(f, "box.img") }, "no file"},
		"raw":           {metadata(`{"provider":"libvirt","format":"raw"}`), `the format "raw"`},
		"not qcow2":     {func(f map[string]string) { f["box.img"] = strings.Repeat("x", 512) }, "not a qcow2 file"},
		"short":         {func(f map[string]string) { f["box.img"] = "QFI\xfb" }, "not a qcow2 file"},
		"version":       {disk(func(h []byte) { h[7] = 4 }), "unknown version"},
		"backing file":  {disk(func(h []byte) { h[15], h[19] = 200, 11 }), "backing file"},
		"external data": {disk(func(h []byte) { h[79] = 4 }), "external data file"},
		"new feature":   {disk(func(h []byte) { h[72] = 1 }), "does not know"},
		"encrypted":     {disk(func(h []byte) { h[35] = 1 }), "encrypted"},
		"no size":       {disk(func(h []byte) { binary.BigEndian.PutUint64(h[24:], 0) }), "no usable size"},
		"path outside":  {metadata(`{"provider":"libvirt","disks":[{"path":"../../x"}]}`), "not the name of a file"},
		"absolute path": {metadata(`{"provider":"libvirt","disks":[{"path":"/etc/shadow"}]}`), "not the name of a file"},
		"twice":         {metadata(`{"provider":"libvirt","disks":[{"path":"box.img"},{"path":"box.img"}]}`), "twice"},
		"wrong kind":    {metadata(`{"provider":"libvirt","disks":"box.img"}`), "does not describe disks"},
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
			h.nothing()
		})
	}
}

func TestFailedUpIsCleanedUp(t *testing.T) {
	for _, broken := range []string{"vol-create", "vol-upload", "net-define", "net-start", "define", "start"} {
		t.Run(broken, func(t *testing.T) {
			h := newHarness(t, basic)
			h.addBox(defaultBox())
			h.host.fail[broken] = "boom"
			m, err := h.run("up")
			if !errors.Is(err, ErrVirsh) || !strings.Contains(err.Error(), "boom") {
				t.Fatalf("up: %v", err)
			}
			h.nothing()
			if m.ID() != "" {
				t.Error("the ID was kept")
			}
		})
	}
}

// An "up" that could not clean up is finished by the next one.
func TestNextUpCleansUp(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	h.host.fail["vol-upload"], h.host.fail["vol-delete"] = "boom", "boom"
	if _, err := h.run("up"); !errors.Is(err, ErrVirsh) {
		t.Fatalf("up: %v", err)
	}
	if len(h.host.volumes) != 1 {
		t.Fatalf("volumes %v", h.host.volumes)
	}
	clear(h.host.fail)
	h.do("up")
	if len(h.host.volumes) != 2 || len(h.host.content) != 1 {
		t.Errorf("volumes %v", h.host.volumes)
	}
	h.do("destroy")
	h.nothing()
}

func TestBootTimeoutKeepsTheMachine(t *testing.T) {
	h := newHarness(t, vagrantfile(`  config.vm.boot_timeout = 1`))
	h.addBox(defaultBox())
	h.guest.unready, h.host.noLease = true, true
	_, err := h.run("up")
	if !errors.Is(err, ErrBootTimeout) || !strings.Contains(err.Error(), "never asked for an address") {
		t.Fatalf("up: %v", err)
	}
	h.only()
}

func TestMachineOfOthersIsNotTouched(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	h.do("up")
	vm, d := h.only()
	// As if it was made again with other tools.
	vm.text = strings.Replace(vm.text, d.Metadata.Owner.Home, "someone else", 1)
	for _, name := range []action.Name{"up", "halt", "destroy", "reload", "suspend"} {
		if _, err := h.run(name); !errors.Is(err, ErrNotOurs) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if vm.state != "running" {
		t.Errorf("state %s", vm.state)
	}
}

func TestBoxVolumeInUseIsKept(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	m := h.do("up")
	rec := record{}
	data, err := m.Data().ReadFile(recordFile)
	if err != nil || json.Unmarshal(data, &rec) != nil {
		t.Fatal(err)
	}
	// Someone made a disk on top of it, in another pool.
	h.host.volumes["other/mine"] = volume{Name: "mine", Backing: &volumeBacking{Path: "/pool/" + rec.Boxes[0]}}
	h.do("destroy")
	if _, ok := h.host.volumes["default/"+rec.Boxes[0]]; !ok || len(h.host.volumes) != 2 {
		t.Errorf("volumes %v", h.host.volumes)
	}
}

func TestLifecycle(t *testing.T) {
	h := newHarness(t, vagrantfile(`  config.vm.provision "shell", inline: "true"`))
	h.addBox(defaultBox())
	h.do("up")
	vm, _ := h.only()
	h.host.took()

	h.do("suspend")
	wantNotes(t, h.host.took(), "managedsave")
	h.do("suspend")
	wantNotes(t, h.host.took())
	if _, err := h.run("snapshot_save", snapshot(core.SnapshotRequest{Name: "x"})); !errors.Is(err, ErrSnapshotSuspended) {
		t.Errorf("a snapshot of a suspended machine: %v", err)
	}
	h.do("resume")
	wantNotes(t, h.host.took(), "start", "secure", "provision")
	h.do("suspend")
	h.do("halt")
	wantNotes(t, h.host.took(), "managedsave", "managedsave-remove")
	if _, err := h.run("resume"); !errors.Is(err, ErrNotSuspended) {
		t.Errorf("resume of a machine that is off: %v", err)
	}
	h.do("up")
	h.host.took()

	vm.state = "paused"
	h.do("up")
	wantNotes(t, h.host.took(), "resume", "provision")
	vm.state = "in shutdown"
	if _, err := h.run("up"); !errors.Is(err, ErrBusy) {
		t.Errorf("up of a machine that goes down: %v", err)
	}
	vm.state = "running"

	h.do("reload")
	wantNotes(t, h.host.took(), "guest halt", "define", "folders prepare", "start", "secure", "folders enable", "provision")
	if _, err := h.run("package"); !errors.Is(err, ErrPackage) {
		t.Errorf("package: %v", err)
	}
}

func TestSnapshots(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	h.do("up")
	vm, _ := h.only()
	for _, name := range []string{"", "a/b", ".hidden", "a\nb", "first one"} {
		if _, err := h.run("snapshot_save", snapshot(core.SnapshotRequest{Name: name})); !errors.Is(err, ErrSnapshotName) {
			t.Errorf("%q: %v", name, err)
		}
	}
	h.do("snapshot_save", snapshot(core.SnapshotRequest{Name: "--live"}))
	h.do("halt")
	h.do("snapshot_save", snapshot(core.SnapshotRequest{Name: "off"}))
	names, err := h.machine().Provider().(core.Snapshotter).Snapshots(t.Context())
	if err != nil || !slices.Equal(names, []string{"--live", "off"}) {
		t.Errorf("snapshots %q %v", names, err)
	}
	h.host.took()

	h.do("snapshot_restore", snapshot(core.SnapshotRequest{Name: "--live"}))
	wantNotes(t, h.host.took(), "snapshot-revert", "secure", "provision")
	h.do("snapshot_restore", snapshot(core.SnapshotRequest{Name: "--live", NoStart: true}))
	if wantNotes(t, h.host.took(), "destroy", "snapshot-revert", "managedsave"); !vm.saved {
		t.Error("the restored machine is not suspended")
	}
	h.do("snapshot_restore", snapshot(core.SnapshotRequest{Name: "off", Delete: true}))
	wantNotes(t, h.host.took(), "managedsave-remove", "snapshot-revert", "snapshot-delete",
		"define", "folders prepare", "start", "secure", "folders enable", "provision")
	if _, err := h.run("snapshot_restore", snapshot(core.SnapshotRequest{Name: "off"})); !errors.Is(err, ErrSnapshotNotFound) {
		t.Errorf("restore of a snapshot that is gone: %v", err)
	}
	if vm.state != "running" {
		t.Error("a snapshot that is not there turned the machine off")
	}
	h.do("destroy")
	h.nothing()
}

func TestUsable(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*platform.Platform, *fakeLibvirt)
		want   error
	}{
		"fine":        {func(*platform.Platform, *fakeLibvirt) {}, nil},
		"Windows":     {func(p *platform.Platform, _ *fakeLibvirt) { p.OS = "windows" }, ErrLinuxOnly},
		"arm64":       {func(p *platform.Platform, _ *fakeLibvirt) { p.Arch = "arm64" }, ErrArch},
		"no virsh":    {func(_ *platform.Platform, f *fakeLibvirt) { f.noVirsh = true }, ErrNoVirsh},
		"no libvirtd": {func(_ *platform.Platform, f *fakeLibvirt) { f.fail["uri"] = "No such file or directory" }, ErrNoConnection},
		"no right":    {func(_ *platform.Platform, f *fakeLibvirt) { f.fail["uri"] = "authentication unavailable" }, ErrNotAllowed},
		"a session": {func(p *platform.Platform, _ *fakeLibvirt) {
			p.LookupEnv = func(string) (string, bool) { return "qemu:///session", true }
		}, ErrURI},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, basic)
			o := h.options()
			tt.change(&o.Platform, h.host)
			if err := Descriptor(o).Usable(t.Context()); !errors.Is(err, tt.want) {
				t.Errorf("usable: %v, want %v", err, tt.want)
			}
		})
	}
}

func TestNewestLease(t *testing.T) {
	const mac = "52:54:00:01:02:03"
	for name, tt := range map[string]struct {
		lines []string
		want  string
	}{
		"none":          {nil, ""},
		"newest":        {[]string{" 2026-01-01 10:00:00  " + mac + "  ipv4  10.0.0.5/24  -  -", " 2026-01-02 09:00:00  " + mac + "  ipv4  10.0.0.6/24  -  -"}, "10.0.0.6"},
		"other machine": {[]string{" 2026-01-01 10:00:00  52:54:00:00:00:00  ipv4  10.0.0.5/24  -  -"}, ""},
		"ipv6":          {[]string{" 2026-01-01 10:00:00  " + mac + "  ipv6  fe80::1/64  ipv4 1.2.3.4/8"}, ""},
	} {
		if got := newestLease(tt.lines, mac); got != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

func TestCompileNetworksRefuses(t *testing.T) {
	for option, want := range map[string]string{
		`ip: "10.0.0"`:                           "not an IPv4 or IPv6 address",
		`auto_config: false`:                     "needs ip",
		`ip: "10.0.0.5", type: "dhcp6"`:          "must be",
		`ip: "fd00::5", type: "dhcp"`:            "only works with IPv4",
		`ip: "10.0.0.5", netmask: "255.0.255.0"`: "not a netmask",
		`ip: "10.0.0.5", netmask: "30"`:          "a length of",
		`ip: "10.0.0.5", mac: "010000000001"`:    "hardware address",
		`ip: "10.0.0.5", mac: "xyz"`:             "hardware address",
		`ip: "10.0.0.255"`:                       "belongs to",
	} {
		h := newHarness(t, vagrantfile(`  config.vm.network "private_network", `+option))
		_, err := compileNetworks(h.machine().Config())
		if !errors.Is(err, ErrNetworkInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", option, err, want)
		}
	}
	twice := newHarness(t, vagrantfile(`  config.vm.network "private_network", ip: "10.0.0.5"`,
		`  config.vm.network "private_network", ip: "10.0.0.6"`))
	cfg := twice.machine().Config()
	if _, err := compileNetworks(cfg); !errors.Is(err, ErrNetworkInvalid) {
		t.Errorf("two networks of one subnet: %v", err)
	}
}

// Nothing would remember exports and shares that are left, so the machine stays.
func TestDestroyKeepsTheMachineWhenItsFoldersAreNotCleaned(t *testing.T) {
	h := newHarness(t, basic)
	h.addBox(defaultBox())
	h.do("up")
	h.folders.cleanErr = errors.New("still shared")
	if _, err := h.run("destroy"); !errors.Is(err, h.folders.cleanErr) {
		t.Fatalf("err = %v, want the failure of the folders", err)
	}
	h.folders.cleanErr = nil
	h.do("halt")
	h.do("destroy")
	h.nothing()
}

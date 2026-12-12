// SPDX-License-Identifier: MIT

package virtualbox

// The disks of the fake VirtualBox, and the tests of config.vm.disk.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
)

const sata = "SATA Controller|IntelAhci|30"

type fakeMedium struct {
	uuid, parent, path, format string
	mb                         int64
	dvd                        bool
	// forgotten: VirtualBox does not list the disk until its file is opened.
	forgotten bool
}

type fakeStorage struct {
	media       []*fakeMedium
	next        int
	controllers []string // "name|type|ports" of every imported machine
	boxFormat   string   // of the disk of the box, "VMDK" or "VDI"
}

var fakeStorages sync.Map // *fakeVBox to *fakeStorage

func init() {
	for _, word := range []string{
		"import", "list", "showmediuminfo", "createmedium", "clonemedium", "modifymedium", "closemedium", "storageattach",
	} {
		previous := fakeCommands[word]
		fakeCommands[word] = func(f *fakeVBox, a []string) (process.Result, bool) {
			if st, found := fakeStorages.Load(f); found {
				if res, handled := st.(*fakeStorage).run(f, a); handled {
					return res, true
				}
			}
			if previous != nil {
				return previous(f, a)
			}
			return process.Result{}, false
		}
	}
	fakeInfo = append(fakeInfo, storageInfo)
}

// A device is recorded in the machine as "controller|port|device|uuid|path".
func storageInfo(vm *fakeVM) string {
	controllers := vm.extra["controllers"]
	if len(controllers) == 0 {
		return ""
	}
	escape := func(s string) string { return strings.ReplaceAll(s, `\`, `\\`) }
	var b strings.Builder
	fmt.Fprintf(&b, "CfgFile=\"%s\"\n", escape(vm.extra["cfg"][0]))
	for i, c := range controllers {
		p := strings.Split(c, "|")
		fmt.Fprintf(&b, "storagecontrollername%d=\"%s\"\nstoragecontrollertype%d=\"%s\"\n"+
			"storagecontrollermaxportcount%d=\"%s\"\n", i, p[0], i, p[1], i, p[2])
	}
	for _, line := range vm.extra["devices"] {
		p := strings.Split(line, "|")
		fmt.Fprintf(&b, "\"%s-%s-%s\"=\"%s\"\n", p[0], p[1], p[2], escape(p[4]))
		if p[3] != "" {
			fmt.Fprintf(&b, "\"%s-ImageUUID-%s-%s\"=\"%s\"\n", p[0], p[1], p[2], p[3])
		}
	}
	return b.String()
}

func failed(format string, args ...any) process.Result {
	return process.Result{ExitCode: 1, Stderr: []byte("VBoxManage: error: " + fmt.Sprintf(format, args...) + "\n")}
}

func (s *fakeStorage) register(m fakeMedium) *fakeMedium {
	s.next++
	m.uuid = fmt.Sprintf("10000000-0000-0000-0000-%012d", s.next)
	s.media = append(s.media, &m)
	return &m
}

func (s *fakeStorage) lookup(idOrPath string) *fakeMedium {
	for _, m := range s.media {
		if m.uuid == idOrPath || m.path == idOrPath {
			return m
		}
	}
	return nil
}

// users returns the machines that hold the medium.
func users(f *fakeVBox, uuid string) []*fakeVM {
	var out []*fakeVM
	for _, vm := range f.vms {
		if slices.ContainsFunc(vm.extra["devices"], func(d string) bool { return strings.Split(d, "|")[3] == uuid }) {
			out = append(out, vm)
		}
	}
	return out
}

func option(a []string, name string) string {
	if i := slices.Index(a, name); i >= 0 {
		return a[i+1]
	}
	return ""
}

func (s *fakeStorage) run(f *fakeVBox, a []string) (process.Result, bool) {
	switch a[0] {
	case "import":
		if a[len(a)-1] == "--dry-run" {
			return process.Result{}, false
		}
		res := f.importAppliance(a[1:])
		s.furnish(f, f.vms[len(f.vms)-1])
		return res, true
	case "list":
		if len(a) != 3 || a[2] != "hdds" {
			return process.Result{}, false
		}
		return ok(s.list(f)), true
	case "showmediuminfo":
		m := s.lookup(a[2])
		if m == nil {
			return failed("no medium %s", a[2]), true
		}
		m.forgotten = false
		return ok(fmt.Sprintf("UUID:           %s\nParent UUID:    base\nLocation:       %s\n"+
			"Storage format: %s\nCapacity:       %d MBytes\n", m.uuid, m.path, m.format, m.mb)), true
	case "createmedium":
		bytes, err := strconv.ParseInt(option(a, "--sizebyte"), 10, 64)
		if err != nil {
			return failed("size"), true
		}
		return s.newDisk(option(a, "--filename"), option(a, "--format"), bytes>>20), true
	case "clonemedium":
		m := s.lookup(a[2])
		if m == nil {
			return failed("no medium %s", a[2]), true
		}
		return s.newDisk(a[3], option(a, "--format"), m.mb), true
	case "modifymedium":
		m := s.lookup(a[2])
		bytes, err := strconv.ParseInt(option(a, "--resizebyte"), 10, 64)
		if m == nil || err != nil || m.format == "VMDK" {
			return failed("cannot resize"), true
		}
		m.mb = bytes >> 20
		return ok(""), true
	case "closemedium":
		return s.close(f, a), true
	case "storageattach":
		return s.attach(f, a), true
	}
	return process.Result{}, false
}

// furnish gives an imported machine its controllers and the disk of the box.
func (s *fakeStorage) furnish(f *fakeVBox, vm *fakeVM) {
	dir := filepath.Join(f.folder, vm.name)
	path := filepath.Join(dir, "box-disk001."+strings.ToLower(s.boxFormat))
	if err := errors.Join(os.MkdirAll(dir, 0o750), os.WriteFile(path, []byte("box"), 0o600)); err != nil {
		panic(err)
	}
	m := s.register(fakeMedium{path: path, format: s.boxFormat, mb: 10240})
	vm.extra["cfg"] = []string{filepath.Join(dir, vm.name+".vbox")}
	vm.extra["controllers"] = s.controllers
	// The disk goes on the last controller, as with IDE and SATA.
	name, _, _ := strings.Cut(s.controllers[len(s.controllers)-1], "|")
	vm.extra["devices"] = []string{name + "|0|0|" + m.uuid + "|" + path}
}

func (s *fakeStorage) newDisk(path, format string, mb int64) process.Result {
	if fileExists(path) {
		return failed("%s exists", path)
	}
	if err := os.WriteFile(path, []byte("disk"), 0o600); err != nil {
		return failed("%v", err)
	}
	m := s.register(fakeMedium{path: path, format: format, mb: mb})
	return ok("Medium created. UUID: " + m.uuid + "\n")
}

func (s *fakeStorage) list(f *fakeVBox) string {
	var b strings.Builder
	for _, m := range s.media {
		if m.dvd || m.forgotten {
			continue
		}
		parent := m.parent
		if parent == "" {
			parent = "base"
		}
		fmt.Fprintf(&b, "UUID:           %s\nParent UUID:    %s\nLocation:       %s\n"+
			"Storage format: %s\nCapacity:       %d MBytes\n", m.uuid, parent, m.path, m.format, m.mb)
		for i, vm := range users(f, m.uuid) {
			key := "In use by VMs:"
			if i > 0 {
				key = ""
			}
			fmt.Fprintf(&b, "%-16s%s (UUID: %s)\n", key, vm.name, vm.id)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (s *fakeStorage) close(f *fakeVBox, a []string) process.Result {
	m := s.lookup(a[2])
	switch {
	case m == nil:
		return failed("Could not find a medium (VBOX_E_OBJECT_NOT_FOUND)")
	case len(users(f, m.uuid)) > 0:
		return failed("%s is still attached", m.path)
	}
	s.media = slices.DeleteFunc(s.media, func(o *fakeMedium) bool { return o == m })
	if slices.Contains(a, "--delete") {
		if err := os.Remove(m.path); err != nil {
			return failed("%v", err)
		}
	}
	return ok("")
}

func (s *fakeStorage) attach(f *fakeVBox, a []string) process.Result {
	vm := f.find(a[1])
	if vm == nil {
		return notFound(a[1])
	}
	if vm.state != "poweroff" && vm.state != "aborted" {
		return failed("the machine is %s", vm.state)
	}
	slot := option(a, "--storagectl") + "|" + option(a, "--port") + "|" + option(a, "--device") + "|"
	devices := slices.DeleteFunc(slices.Clone(vm.extra["devices"]), func(d string) bool {
		return strings.HasPrefix(d, slot)
	})
	if target := option(a, "--medium"); target != "none" {
		m := s.lookup(target)
		if m == nil && fileExists(target) {
			m = s.register(fakeMedium{path: target, dvd: option(a, "--type") == "dvddrive"})
		}
		if m == nil {
			return failed("no medium %s", target)
		}
		devices = append(devices, slot+m.uuid+"|"+m.path)
	}
	vm.extra["devices"] = devices
	return ok("")
}

// withDisks gives the fake VirtualBox of a test disks, on SATA unless other
// controllers are named.
func (h *harness) withDisks(controllers ...string) *fakeStorage {
	if len(controllers) == 0 {
		controllers = []string{sata}
	}
	s := &fakeStorage{controllers: controllers, boxFormat: "VMDK"}
	fakeStorages.Store(h.vbox, s)
	h.t.Cleanup(func() { fakeStorages.Delete(h.vbox) })
	return s
}

// devices maps "controller port device" to the file name of what it holds.
func (h *harness) devices() map[string]string {
	out := map[string]string{}
	for _, line := range h.only().extra["devices"] {
		p := strings.Split(line, "|")
		out[p[0]+" "+p[1]+" "+p[2]] = filepath.Base(p[4])
	}
	return out
}

// folder is the folder of the only machine.
func (h *harness) folder() string {
	return filepath.Dir(h.only().extra["cfg"][0])
}

func (h *harness) records() []diskRecord {
	h.t.Helper()
	m := h.machine()
	records, err := loadDisks(&session{m: m})
	if err != nil {
		h.t.Fatal(err)
	}
	return records
}

func (h *harness) halt() {
	h.t.Helper()
	if _, err := h.run("halt"); err != nil {
		h.t.Fatalf("halt: %v", err)
	}
}

// reconfigure turns the machine off, changes the Vagrantfile and forgets the
// commands of before.
func (h *harness) reconfigure(body string) {
	h.t.Helper()
	h.halt()
	h.write(configured(body))
	h.vbox.lines = nil
}

// mediaChanges are the commands that change a disk or what is attached.
func (h *harness) mediaChanges() []string {
	var out []string
	for _, line := range h.vbox.changes() {
		for _, word := range []string{"createmedium", "clonemedium", "modifymedium", "closemedium", "storageattach"} {
			if strings.HasPrefix(line, word+" ") {
				out = append(out, line)
			}
		}
	}
	return out
}

func disksUp(t *testing.T, body string) (*harness, *fakeStorage) {
	t.Helper()
	h := newHarness(t, configured(body))
	s := h.withDisks()
	h.addBox()
	h.up()
	return h, s
}

func (s *fakeStorage) named(t *testing.T, name string) *fakeMedium {
	t.Helper()
	for _, m := range s.media {
		if filepath.Base(m.path) == name {
			return m
		}
	}
	t.Fatalf("no medium %q", name)
	return nil
}

const dataDisk = `  config.vm.disk :disk, name: "data", size: "2GB"`

func TestDiskIsCreatedOnce(t *testing.T) {
	h, s := disksUp(t, dataDisk)
	want := map[string]string{"SATA Controller 0 0": "box-disk001.vmdk", "SATA Controller 1 0": "data.vdi"}
	if got := h.devices(); !equalMaps(got, want) {
		t.Errorf("devices = %v, want %v", got, want)
	}
	disk := s.named(t, "data.vdi")
	if disk.mb != 2048 || disk.path != filepath.Join(h.folder(), "data.vdi") {
		t.Errorf("disk = %+v", disk)
	}
	records := h.records()
	if len(records) != 1 || records[0].UUID != disk.uuid || !records[0].Created || records[0].Port != 1 {
		t.Errorf("records = %+v", records)
	}

	h.reconfigure(dataDisk)
	h.up()
	if got := h.mediaChanges(); len(got) != 0 {
		t.Errorf("the second up changed the disks: %q", got)
	}
}

func equalMaps(a, b map[string]string) bool { return fmt.Sprint(a) == fmt.Sprint(b) }

func TestDiskGrows(t *testing.T) {
	h, s := disksUp(t, dataDisk)
	h.reconfigure(`  config.vm.disk :disk, name: "data", size: "3GB"`)
	h.up()
	disk := s.named(t, "data.vdi")
	want := []string{"modifymedium disk " + disk.uuid + " --resizebyte 3221225472"}
	if got := h.mediaChanges(); !slices.Equal(got, want) {
		t.Errorf("commands = %q, want %q", got, want)
	}
}

// A VMDK cannot be resized, so a copy takes its place.
func TestPrimaryDiskGrowsAsACopy(t *testing.T) {
	primary := `  config.vm.disk :disk, primary: true, size: "20GB"`
	h, s := disksUp(t, primary)
	disk := s.named(t, "box-disk001.vdi")
	if disk.mb != 20480 {
		t.Errorf("capacity = %d", disk.mb)
	}
	if got := h.devices(); len(got) != 1 || got["SATA Controller 0 0"] != "box-disk001.vdi" {
		t.Errorf("devices = %v", got)
	}
	if fileExists(filepath.Join(h.folder(), "box-disk001.vmdk")) {
		t.Error("the old disk is still there")
	}
	// The disk of the box is not vgo's to remove later.
	if records := h.records(); len(records) != 0 {
		t.Errorf("records = %+v", records)
	}
	lines := h.vbox.changes()
	if index(t, lines, "storageattach ") > index(t, lines, "closemedium ") {
		t.Errorf("the old disk was closed before the new one was attached:\n%s", strings.Join(lines, "\n"))
	}

	h.reconfigure(primary)
	h.up()
	if got := h.mediaChanges(); len(got) != 0 {
		t.Errorf("the second up changed the disks: %q", got)
	}
}

func TestAFailedResizeKeepsTheDisk(t *testing.T) {
	for _, tt := range []struct {
		name, command string
		after         bool
	}{
		{"clone", "clonemedium", false},
		{"clone half done", "clonemedium", true},
		{"resize", "modifymedium", false},
		{"attach", "storageattach", false},
		{"attach reported as failed", "storageattach", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h, s := disksUp(t, "")
			h.reconfigure(`  config.vm.disk :disk, primary: true, size: "20GB"`)
			// Once for each of the three tries of the first command.
			times := 3
			if tt.command == "clonemedium" {
				times = 1
			}
			h.vbox.fail[tt.command] = &failure{stderr: "VBoxManage: error: disk full", times: times, after: tt.after}
			if _, err := h.run("up"); err == nil {
				t.Fatal("up did not fail")
			}
			if got := h.devices(); got["SATA Controller 0 0"] != "box-disk001.vmdk" {
				t.Errorf("devices = %v\n%s", got, strings.Join(h.vbox.changes(), "\n"))
			}
			old := s.named(t, "box-disk001.vmdk")
			if !fileExists(old.path) || old.mb != 10240 {
				t.Errorf("the original disk = %+v", old)
			}
			if fileExists(filepath.Join(h.folder(), "box-disk001.vdi")) || len(s.media) != 1 {
				t.Errorf("the copy was left behind: %d media", len(s.media))
			}
		})
	}
}

func TestRemovedDisksAreDeletedOnlyWhenVgoMadeThem(t *testing.T) {
	h, s := disksUp(t, dataDisk)
	// The user attaches a disk of their own.
	own := filepath.Join(h.folder(), "mine.vdi")
	if err := os.WriteFile(own, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	mine := s.register(fakeMedium{path: own, format: "VDI", mb: 100})
	id := h.only().id
	vm := h.vbox.find(id)
	vm.extra["devices"] = append(vm.extra["devices"], "SATA Controller|2|0|"+mine.uuid+"|"+own)

	h.reconfigure("")
	h.up()
	want := map[string]string{"SATA Controller 0 0": "box-disk001.vmdk", "SATA Controller 2 0": "mine.vdi"}
	if got := h.devices(); !equalMaps(got, want) {
		t.Errorf("devices = %v, want %v", got, want)
	}
	if fileExists(filepath.Join(h.folder(), "data.vdi")) || !fileExists(own) {
		t.Error("the wrong files were deleted")
	}
	if records := h.records(); len(records) != 0 {
		t.Errorf("records = %+v", records)
	}
}

// A disk the machine holds under the name is used, and never becomes vgo's.
func TestDiskOfTheSameNameIsNotAdopted(t *testing.T) {
	h, s := disksUp(t, "")
	own := filepath.Join(h.folder(), "data.vdi")
	if err := os.WriteFile(own, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	mine := s.register(fakeMedium{path: own, format: "VDI", mb: 2048})
	vm := h.vbox.find(h.only().id)
	vm.extra["devices"] = append(vm.extra["devices"], "SATA Controller|3|0|"+mine.uuid+"|"+own)

	h.reconfigure(dataDisk)
	h.up()
	if got := h.mediaChanges(); len(got) != 0 {
		t.Errorf("commands = %q", got)
	}
	h.reconfigure("")
	h.up()
	if got := h.mediaChanges(); len(got) != 0 || !fileExists(own) {
		t.Errorf("a disk vgo did not make was taken away: %q", got)
	}
}

func TestDiskIsConnectedAgain(t *testing.T) {
	h, s := disksUp(t, dataDisk)
	// As a restored snapshot from before the disk would.
	vm := h.vbox.find(h.only().id)
	vm.extra["devices"] = vm.extra["devices"][:1]

	h.reconfigure(dataDisk)
	h.up()
	disk := s.named(t, "data.vdi")
	got := h.mediaChanges()
	if len(got) != 1 || !strings.HasSuffix(got[0], "--type hdd --medium "+disk.uuid) {
		t.Errorf("commands = %q", got)
	}
}

func TestAForgottenDiskIsNotMadeAgain(t *testing.T) {
	h, s := disksUp(t, dataDisk)
	vm := h.vbox.find(h.only().id)
	vm.extra["devices"] = vm.extra["devices"][:1]
	disk := s.named(t, "data.vdi")
	disk.forgotten = true

	h.reconfigure(dataDisk)
	h.up()
	if got := h.mediaChanges(); len(got) != 1 || !strings.HasSuffix(got[0], "--medium "+disk.uuid) {
		t.Errorf("commands = %q", got)
	}
}

// Another disk under the path of a recorded one is not vgo's.
func TestAnotherFileAtARecordedPathIsLeftAlone(t *testing.T) {
	h, s := disksUp(t, dataDisk)
	vm := h.vbox.find(h.only().id)
	vm.extra["devices"] = vm.extra["devices"][:1]
	disk := s.named(t, "data.vdi")
	disk.uuid = "20000000-0000-0000-0000-000000000001"

	h.reconfigure(dataDisk)
	if _, err := h.run("up"); !errors.Is(err, ErrDisk) {
		t.Errorf("up = %v", err)
	}
	h.write(configured(""))
	h.up()
	if len(h.mediaChanges()) != 0 || !fileExists(disk.path) {
		t.Errorf("commands = %q", h.mediaChanges())
	}
}

// The file a grown primary disk would take is one a new disk asks for.
func TestTwoDisksDoNotShareAFile(t *testing.T) {
	h, s := disksUp(t, "")
	h.reconfigure(`  config.vm.disk :disk, name: "box-disk001", size: "1GB"` + "\n" +
		`  config.vm.disk :disk, primary: true, size: "20GB"`)
	h.up()
	if s.named(t, "box-disk001.vdi").mb != 1024 || s.named(t, "box-disk001-1.vdi").mb != 20480 {
		t.Errorf("devices = %v", h.devices())
	}
}

func TestDiskRefusals(t *testing.T) {
	// snapshot puts an image on top of a disk, as taking a snapshot does.
	snapshot := func(h *harness, s *fakeStorage, name string) {
		base := s.named(t, name)
		image := s.register(fakeMedium{path: base.path + ".snap" + filepath.Ext(name), parent: base.uuid,
			format: base.format, mb: base.mb})
		vm := h.vbox.find(h.only().id)
		for i, d := range vm.extra["devices"] {
			if p := strings.Split(d, "|"); p[3] == base.uuid {
				p[3], p[4] = image.uuid, image.path
				vm.extra["devices"][i] = strings.Join(p, "|")
			}
		}
	}
	tests := []struct {
		name, body string
		prepare    func(*harness, *fakeStorage)
		want       error
	}{
		{"shrink the primary", `config.vm.disk :disk, primary: true, size: "5GB"`, nil, ErrDiskShrink},
		{"shrink a disk", `config.vm.disk :disk, name: "data", size: "1GB"`, nil, ErrDiskShrink},
		{"grow with a snapshot", `config.vm.disk :disk, name: "data", size: "3GB"`,
			func(h *harness, s *fakeStorage) { snapshot(h, s, "data.vdi") }, ErrDisk},
		{"grow the primary with a snapshot", `config.vm.disk :disk, primary: true, size: "20GB"` + "\n" + dataDisk,
			func(h *harness, s *fakeStorage) { snapshot(h, s, "box-disk001.vmdk") }, ErrDisk},
		{"a file vgo did not make", `config.vm.disk :disk, name: "other", size: "1GB"`,
			func(h *harness, _ *fakeStorage) {
				if err := os.WriteFile(filepath.Join(h.folder(), "other.vdi"), []byte("mine"), 0o600); err != nil {
					t.Fatal(err)
				}
			}, ErrDisk},
		// The first of the two would fit; neither is made.
		{"too many", `config.vm.disk :disk, name: "a", size: "1GB"` + "\n" +
			`config.vm.disk :disk, name: "b", size: "1GB"`,
			func(h *harness, _ *fakeStorage) {
				vm := h.vbox.find(h.only().id)
				vm.extra["controllers"] = []string{"SATA Controller|IntelAhci|2"}
			}, ErrDiskLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, s := disksUp(t, dataDisk)
			if tt.prepare != nil {
				tt.prepare(h, s)
			}
			h.reconfigure(tt.body)
			_, err := h.run("up")
			if !errors.Is(err, tt.want) {
				t.Fatalf("up = %v, want %v", err, tt.want)
			}
			if got := h.mediaChanges(); len(got) != 0 {
				t.Errorf("something was changed: %q", got)
			}
		})
	}
}

// A snapshot holds a disk that is no longer configured, so it stays.
func TestRemovedDiskWithASnapshotStays(t *testing.T) {
	h, s := disksUp(t, dataDisk)
	base := s.named(t, "data.vdi")
	s.register(fakeMedium{path: base.path + ".snap.vdi", parent: base.uuid, format: "VDI", mb: base.mb})
	h.reconfigure("")
	h.up()
	if got := h.mediaChanges(); len(got) != 0 {
		t.Errorf("commands = %q", got)
	}
	if !strings.Contains(h.ui.Text(), "snapshots") || len(h.records()) != 1 {
		t.Errorf("records = %+v\n%s", h.records(), h.ui.Text())
	}
}

func TestDVD(t *testing.T) {
	dvd := `  config.vm.disk :dvd, name: "tools", file: "tools.iso"`
	h := newHarness(t, configured(dvd))
	h.withDisks("IDE Controller|PIIX4|2", sata)
	h.addBox()
	image := filepath.Join(h.project, "tools.iso")
	if err := os.WriteFile(image, []byte("iso"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.up()
	want := map[string]string{"SATA Controller 0 0": "box-disk001.vmdk", "IDE Controller 0 0": "tools.iso"}
	if got := h.devices(); !equalMaps(got, want) {
		t.Errorf("devices = %v, want %v", got, want)
	}

	h.reconfigure("")
	h.up()
	if got := h.devices(); len(got) != 1 {
		t.Errorf("devices = %v", got)
	}
	if !fileExists(image) || len(h.vbox.ran("closemedium")) != 0 {
		t.Error("the image of the user was removed")
	}
}

func TestRenamedDVD(t *testing.T) {
	h := newHarness(t, configured(`  config.vm.disk :dvd, name: "a", file: "tools.iso"`))
	h.withDisks()
	h.addBox()
	if err := os.WriteFile(filepath.Join(h.project, "tools.iso"), []byte("iso"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.up()
	h.reconfigure(`  config.vm.disk :dvd, name: "b", file: "tools.iso"`)
	h.up()
	records := h.records()
	if h.devices()["SATA Controller 1 0"] != "tools.iso" || len(records) != 1 || records[0].Name != "b" {
		t.Errorf("devices %v, records %+v", h.devices(), records)
	}
}

func TestDiskSpaceIsAskedAboutBeforeAnythingIsMade(t *testing.T) {
	h, _ := disksUp(t, "")
	h.reconfigure(`  config.vm.disk :disk, name: "big", size: "2TB"`)
	h.ui.Answers = []string{"n"}
	if _, err := h.run("up"); !errors.Is(err, ErrDiskSpace) {
		t.Fatalf("up = %v", err)
	}
	if got := h.mediaChanges(); len(got) != 0 {
		t.Errorf("commands = %q", got)
	}
	_, err := h.run("up", flag(core.IgnoreDiskSpaceKey))
	if err != nil || len(h.vbox.ran("createmedium")) != 1 {
		t.Errorf("up = %v, commands %q", err, h.mediaChanges())
	}
}

func TestFailedDiskCreationLeavesNothing(t *testing.T) {
	for _, command := range []string{"createmedium", "storageattach"} {
		t.Run(command, func(t *testing.T) {
			h, s := disksUp(t, "")
			h.reconfigure(dataDisk)
			h.vbox.fail[command] = &failure{stderr: "VBoxManage: error: no", times: 3,
				after: command == "createmedium"}
			if _, err := h.run("up"); err == nil {
				t.Fatal("up did not fail")
			}
			if fileExists(filepath.Join(h.folder(), "data.vdi")) || len(s.media) != 1 || len(h.records()) != 0 {
				t.Errorf("%d media, records %+v", len(s.media), h.records())
			}
		})
	}
}

func TestUnsupportedDisks(t *testing.T) {
	for name, line := range map[string]string{
		"file on a disk":  `config.vm.disk :disk, name: "a", size: "1GB", file: "tools.iso"`,
		"size on a dvd":   `config.vm.disk :dvd, name: "a", file: "tools.iso", size: "1GB"`,
		"format of a dvd": `config.vm.disk :dvd, name: "a", file: "tools.iso", disk_ext: "vdi"`,
		"tiny":            `config.vm.disk :disk, name: "a", size: 100`,
		"options":         `config.vm.disk :disk, name: "a", size: "1GB", virtualbox__variant: "Fixed"`,
		"reserved name":   `config.vm.disk :disk, name: "vgo-cloud_init-disk", size: "1GB"`,
		"empty cloud":     `config.vm.cloud_init content_type: "text/cloud-config"`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, configured(line))
			h.withDisks()
			h.addBox()
			if err := os.WriteFile(filepath.Join(h.project, "tools.iso"), []byte("iso"), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := h.run("up")
			if !errors.Is(err, ErrUnsupported) || len(h.vbox.changes()) != 0 {
				t.Errorf("up = %v, commands %q", err, h.vbox.changes())
			}
		})
	}
}

// A primary disk below the size of the box stops the "up" of a new machine,
// which is then removed.
func TestShrinkingTheDiskOfANewMachine(t *testing.T) {
	h := newHarness(t, configured(`  config.vm.disk :disk, primary: true, size: "1GB"`))
	h.withDisks()
	h.addBox()
	if _, err := h.run("up"); !errors.Is(err, ErrDiskShrink) {
		t.Fatalf("up = %v", err)
	}
	if len(h.vbox.machines()) != 0 || len(h.mediaChanges()) != 0 {
		t.Errorf("machines %d, commands %q", len(h.vbox.machines()), h.mediaChanges())
	}
}

// A restored snapshot can leave a disk of vgo detached, which deleting the
// machine does not reach.
func TestDestroyDeletesADetachedDisk(t *testing.T) {
	for _, tt := range []struct {
		name    string
		replace bool // somebody put another disk where it was
	}{{name: "its own"}, {name: "another file in its place", replace: true}} {
		t.Run(tt.name, func(t *testing.T) {
			h, s := disksUp(t, dataDisk)
			disk := s.named(t, "data.vdi")
			h.vbox.mu.Lock()
			for _, vm := range h.vbox.vms {
				vm.extra["devices"] = slices.DeleteFunc(vm.extra["devices"], func(d string) bool {
					return strings.Split(d, "|")[3] == disk.uuid
				})
			}
			if tt.replace {
				disk.uuid = "20000000-0000-0000-0000-000000000001"
			}
			h.vbox.mu.Unlock()
			if _, err := h.run("destroy"); err != nil {
				t.Fatalf("destroy: %v", err)
			}
			if got := len(h.vbox.ran("closemedium disk " + disk.path)); (got != 0) == tt.replace {
				t.Errorf("closed the disk %d times", got)
			}
		})
	}
}

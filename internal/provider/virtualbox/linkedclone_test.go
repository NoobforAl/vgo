// SPDX-License-Identifier: MIT

package virtualbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

// The fake learns linked clones: each disk of the clone is an image on top of
// the disk of the master.
func init() {
	fakeCommands["clonevm"] = func(f *fakeVBox, a []string) (process.Result, bool) {
		source := f.find(a[1])
		if source == nil {
			return notFound(a[1]), true
		}
		want := option(a, "--snapshot")
		if !slices.ContainsFunc(source.extra["snapshots"], func(s string) bool { return strings.HasSuffix(s, " "+want) }) {
			return failed("Could not find a snapshot named '%s'", want), true
		}
		vm := f.create(option(a, "--name"))
		if st, found := fakeStorages.Load(f); found {
			st.(*fakeStorage).link(f, source, vm)
		}
		return process.Result{Stderr: []byte("0%...50%...100%\n")}, true
	}
}

func (s *fakeStorage) link(f *fakeVBox, source, vm *fakeVM) {
	dir := filepath.Join(f.folder, vm.name)
	if err := os.MkdirAll(filepath.Join(dir, "Snapshots"), 0o750); err != nil {
		panic(err)
	}
	vm.extra["cfg"] = []string{filepath.Join(dir, vm.name+".vbox")}
	vm.extra["controllers"] = source.extra["controllers"]
	for _, d := range source.extra["devices"] {
		p := strings.Split(d, "|")
		below := s.lookup(p[3])
		image := s.register(fakeMedium{parent: below.uuid, format: below.format, mb: below.mb})
		image.path = filepath.Join(dir, "Snapshots", "{"+image.uuid+"}"+filepath.Ext(below.path))
		if err := os.WriteFile(image.path, []byte("image"), 0o600); err != nil {
			panic(err)
		}
		vm.extra["devices"] = append(vm.extra["devices"], strings.Join([]string{p[0], p[1], p[2], image.uuid, image.path}, "|"))
	}
}

const linked = `config.vm.provider "virtualbox" do |vb|
    vb.linked_clone = true
  end
`

func linkedHarness(t *testing.T, body string) (*harness, *fakeStorage) {
	t.Helper()
	h := newHarness(t, configured(linked+body))
	s := h.withDisks()
	h.addBox()
	return h, s
}

// sibling is another project of the same user, with the same configuration
// unless body says otherwise.
func (h *harness) sibling(name, body string) *harness {
	h.t.Helper()
	other := &harness{
		t: h.t, project: filepath.Join(filepath.Dir(h.project), name), home: h.home, boxes: h.boxes, vbox: h.vbox,
		ui: &uitest.Recorder{}, env: h.env, free: h.free, hostMB: h.hostMB, os: h.os,
		// Later, so that the names of its machines are its own.
		clock: h.now().Add(time.Hour), listening: map[int]bool{}, interrupt: make(chan struct{}),
	}
	other.guest = &guest{h: other}
	other.folders = &fakeFolders{h: other}
	other.provisioning = &fakeProvisioning{h: other}
	if err := os.MkdirAll(other.project, 0o750); err != nil {
		h.t.Fatal(err)
	}
	other.write(configured(linked + body))
	return other
}

func (h *harness) boxDir() string { return filepath.Dir(h.ovfPath()) }

// masters returns the master machines in VirtualBox.
func (h *harness) masters() []fakeVM {
	return slices.DeleteFunc(h.vbox.machines(), func(vm fakeVM) bool { return !strings.Contains(vm.name, masterSuffix) })
}

func (h *harness) theMaster() fakeVM {
	h.t.Helper()
	all := h.masters()
	if len(all) != 1 {
		h.t.Fatalf("%d masters, want 1", len(all))
	}
	return all[0]
}

// imports counts the imports, without the dry runs.
func (h *harness) imports() int {
	return len(slices.DeleteFunc(h.vbox.ran("import "), func(l string) bool { return strings.HasSuffix(l, "--dry-run") }))
}

func (h *harness) exists(id string) bool {
	return slices.ContainsFunc(h.vbox.machines(), func(vm fakeVM) bool { return vm.id == id })
}

func TestLinkedClonesShareOneMaster(t *testing.T) {
	h, _ := linkedHarness(t, "")
	first := h.up().ID()
	other := h.sibling("second", "")
	second := other.up().ID()

	master := h.theMaster()
	if h.imports() != 1 || first == second || first == master.id || second == master.id {
		t.Errorf("%d imports, machines %s and %s, master %s", h.imports(), first, second, master.id)
	}
	if master.state != "poweroff" || len(h.vbox.ran("startvm "+master.id)) != 0 {
		t.Errorf("the master was started: %+v", master)
	}
	clones := h.vbox.ran("clonevm " + master.id + " --snapshot base --options link --name temp_clone_")
	if len(clones) != 2 {
		t.Errorf("clones: %q", clones)
	}
	// The record of the master is not a change of the box.
	installed, _, err := h.boxes.Find(boxQuery())
	if err != nil {
		t.Fatal(err)
	}
	if findings, err := h.boxes.Verify(t.Context(), installed); err != nil || len(findings) != 0 {
		t.Errorf("box verify = %v, %v", findings, err)
	}

	// Destroying one leaves the other and the master alone.
	must(h, "destroy")
	if h.exists(first) || !h.exists(second) || !h.exists(master.id) {
		t.Errorf("left: %+v", h.vbox.machines())
	}
	must(other, "destroy")
	if h.theMaster().id != master.id {
		t.Error("the master changed")
	}
	h.up()
	if h.imports() != 1 {
		t.Errorf("%d imports", h.imports())
	}
}

func TestParallelLinkedClonesMakeOneMaster(t *testing.T) {
	h, _ := linkedHarness(t, "")
	all := []*harness{h}
	for i := range 4 {
		other := h.sibling(fmt.Sprintf("project%d", i), "")
		other.clock = h.clock.Add(time.Duration(i+1) * time.Hour)
		all = append(all, other)
	}
	// An import that takes its time, so that the others come while it runs.
	h.vbox.onLine = func(line string) {
		if strings.HasPrefix(line, "import ") {
			time.Sleep(50 * time.Millisecond)
		}
	}
	machines := make([]*core.Machine, len(all))
	for i, each := range all {
		machines[i] = each.machine()
	}
	errs := make([]error, len(all))
	var wg sync.WaitGroup
	for i, m := range machines {
		wg.Go(func() { errs[i] = m.Action(t.Context(), "up") })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	if h.imports() != 1 || len(h.vbox.machines()) != len(all)+1 {
		t.Errorf("%d imports, %d machines", h.imports(), len(h.vbox.machines()))
	}
	h.theMaster()
}

// A master that is not finished is removed, and the next run makes a new one.
func TestUnfinishedMasterIsRemoved(t *testing.T) {
	for _, command := range []string{"import " /* the dry run too */, "snapshot "} {
		t.Run(command, func(t *testing.T) {
			h, _ := linkedHarness(t, "")
			prefix := command
			if command == "import " {
				prefix = "import " + h.ovfPath() + " --vsys"
			}
			h.vbox.fail[prefix] = &failure{stderr: "VBoxManage: error: no space\n", times: -1, after: command == "import "}
			if _, err := h.run("up"); !errors.Is(err, driver.ErrCommand) {
				t.Fatalf("up = %v", err)
			}
			if left := h.vbox.machines(); len(left) != 0 {
				t.Errorf("left over: %+v", left)
			}
			delete(h.vbox.fail, prefix)
			h.up()
			h.theMaster()
		})
	}
}

func TestMasterOfAKilledRunIsRemoved(t *testing.T) {
	h, _ := linkedHarness(t, "")
	name := suggested + masterSuffix + "_1_1"
	half := h.vbox.add(name, "poweroff")
	if err := writeMaster(h.boxDir(), masterRecord{Name: name}); err != nil {
		t.Fatal(err)
	}
	h.up()
	if h.exists(half.id) || h.theMaster().name == name {
		t.Errorf("left: %+v", h.vbox.machines())
	}
}

// Only a name that vgo gives a master is ever deleted.
func TestARecordCannotNameAnotherMachine(t *testing.T) {
	h, _ := linkedHarness(t, "")
	theirs := h.vbox.add("other web", "poweroff")
	if err := writeMaster(h.boxDir(), masterRecord{Name: "other web"}); err != nil {
		t.Fatal(err)
	}
	h.up()
	if !h.exists(theirs.id) {
		t.Error("the machine of the user was deleted")
	}
}

func TestMissingMasterIsMadeAgain(t *testing.T) {
	for name, prepare := range map[string]func(h *harness){
		"deleted in VirtualBox": func(h *harness) {
			master := h.theMaster().id
			h.vbox.vms = slices.DeleteFunc(h.vbox.vms, func(vm *fakeVM) bool { return vm.id == master })
		},
		"unreadable record": func(h *harness) {
			if err := os.WriteFile(filepath.Join(h.boxDir(), box.MasterFile), []byte("{"), 0o600); err != nil {
				h.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := linkedHarness(t, "")
			first := h.up().ID()
			prepare(h)
			other := h.sibling("second", "")
			other.up()
			if h.imports() != 2 || !h.exists(first) {
				t.Errorf("%d imports, machines %+v", h.imports(), h.vbox.machines())
			}
			if !strings.Contains(other.ui.Text("warn"), "new ") {
				t.Errorf("warnings: %s", other.ui.Text("warn"))
			}
		})
	}
}

func TestFailedCloneIsRemovedAndTheMasterStays(t *testing.T) {
	h, _ := linkedHarness(t, "")
	h.vbox.fail["clonevm "] = &failure{stderr: "VBoxManage: error: no space\n", times: 1, after: true}
	if _, err := h.run("up"); !errors.Is(err, driver.ErrCommand) {
		t.Fatalf("up = %v", err)
	}
	if left := h.vbox.machines(); len(left) != 1 {
		t.Errorf("left: %+v", left)
	}
	h.theMaster()
	h.up()
	if h.imports() != 1 {
		t.Errorf("%d imports", h.imports())
	}
}

func TestLinkedCloneSnapshotIsMadeWhenMissing(t *testing.T) {
	body := "config.vm.provider(\"virtualbox\") { |vb| vb.linked_clone_snapshot = \"mine\" }"
	h, _ := linkedHarness(t, body)
	h.up()
	h.sibling("second", body).up()
	master := h.theMaster().id
	if got := h.vbox.ran("snapshot " + master + " take mine"); len(got) != 1 {
		t.Errorf("snapshots: %q", got)
	}
	if got := h.vbox.ran("clonevm " + master + " --snapshot mine "); len(got) != 2 {
		t.Errorf("clones: %q", h.vbox.ran("clonevm "))
	}
}

// Somebody can clone a machine of vgo by hand. VirtualBox would unregister it
// under the clone.
func TestDestroyRefusesAMachineWithClones(t *testing.T) {
	h := newHarness(t, project)
	s := h.withDisks()
	h.addBox()
	id := h.up().ID()
	h.vbox.mu.Lock()
	clone := h.vbox.create("other clone")
	s.link(h.vbox, h.vbox.find(id), clone)
	h.vbox.mu.Unlock()

	_, err := h.run("destroy")
	if !errors.Is(err, ErrHasClones) || !strings.Contains(err.Error(), "other clone") {
		t.Fatalf("destroy = %v", err)
	}
	if vm := h.vbox.find(id); vm == nil || vm.state != "running" {
		t.Errorf("the machine was touched: %+v", vm)
	}
	h.vbox.mu.Lock()
	h.vbox.vms = slices.DeleteFunc(h.vbox.vms, func(vm *fakeVM) bool { return vm == clone })
	h.vbox.mu.Unlock()
	must(h, "destroy")
	if h.exists(id) {
		t.Error("the machine is still there")
	}
}

// The disk of a clone grows as a full copy; those of the master are not touched.
func TestDisksOfALinkedCloneGrow(t *testing.T) {
	h, s := linkedHarness(t, "")
	h.up()
	master := h.vbox.find(h.theMaster().id)
	second := filepath.Join(filepath.Dir(master.extra["cfg"][0]), "extra.vdi")
	if err := os.WriteFile(second, []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := s.register(fakeMedium{path: second, format: "VDI", mb: 1024})
	master.extra["devices"] = append(master.extra["devices"], "SATA Controller|1|0|"+m.uuid+"|"+second)
	before := slices.Clone(master.extra["devices"])

	disks := `config.vm.disk :disk, primary: true, size: "20GB"
  config.vm.disk :disk, name: "extra", size: "2GB"`
	other := h.sibling("second", disks)
	vm := h.vbox.find(other.up().ID())
	dir := filepath.Dir(vm.extra["cfg"][0])
	for name, mb := range map[string]int64{"box-disk001.vdi": 20480, "extra.vdi": 2048} {
		grown := s.lookup(filepath.Join(dir, name))
		if grown == nil || grown.mb != mb || grown.parent != "" {
			t.Errorf("%s = %+v", name, grown)
		}
	}
	if !slices.Equal(master.extra["devices"], before) || s.lookup(second).mb != 1024 {
		t.Errorf("the master changed: %q", master.extra["devices"])
	}

	h.vbox.lines = nil
	other.halt()
	other.up()
	if got := h.mediaChanges(); len(got) != 0 {
		t.Errorf("the second up changed the disks: %q", got)
	}
}

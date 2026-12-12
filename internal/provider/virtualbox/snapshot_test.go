// SPDX-License-Identifier: MIT

package virtualbox

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
)

// The fake learns snapshots, kept as "state name". One of a machine that runs
// restores to a saved state.
func init() {
	fail := func(text string) (process.Result, bool) {
		return process.Result{ExitCode: 1, Stderr: []byte("VBoxManage: error: " + text + "\n")}, true
	}
	fakeCommands["snapshot"] = func(f *fakeVBox, a []string) (process.Result, bool) {
		vm := f.find(a[1])
		if vm == nil {
			return notFound(a[1]), true
		}
		kept := vm.extra["snapshots"]
		named := func(s string) bool { _, name, _ := strings.Cut(s, " "); return name == a[3] }
		done := process.Result{Stderr: []byte("0%...50%...100%\n")}
		switch a[2] {
		case "list":
			if len(kept) == 0 {
				return process.Result{ExitCode: 1, Stdout: []byte("This machine does not have any snapshots\n")}, true
			}
			var b strings.Builder
			for i, s := range kept {
				_, name, _ := strings.Cut(s, " ")
				// Each is the child of the one before.
				fmt.Fprintf(&b, "SnapshotName%s=\"%s\"\n", strings.Repeat("-1", i), name)
			}
			return ok(b.String()), true
		case "take":
			state := "poweroff"
			if vm.state != "poweroff" {
				state = "saved"
			}
			vm.extra["snapshots"] = append(kept, state+" "+a[3])
			return ok(""), true
		}
		i := slices.IndexFunc(kept, named)
		if i < 0 {
			return fail("Could not find a snapshot named '" + a[3] + "'")
		}
		switch a[2] {
		case "restore":
			if vm.state == "running" || vm.state == "paused" {
				return fail("Cannot restore a snapshot of a running machine")
			}
			vm.state, _, _ = strings.Cut(kept[i], " ")
		case "delete":
			vm.extra["snapshots"] = slices.Delete(slices.Clone(kept), i, i+1)
		}
		return done, true
	}
}

func snapshot(name string, set ...func(*core.SnapshotRequest)) func(*action.Run) {
	return func(r *action.Run) {
		req := core.SnapshotRequest{Name: name}
		for _, s := range set {
			s(&req)
		}
		core.SnapshotKey.Set(r, req)
	}
}

func noStart(r *core.SnapshotRequest)  { r.NoStart = true }
func thenGone(r *core.SnapshotRequest) { r.Delete = true }

func (h *harness) snapshots() []string {
	h.t.Helper()
	keeper, ok := h.machine().Provider().(core.Snapshotter)
	if !ok {
		h.t.Fatal("the provider keeps no snapshots")
	}
	names, err := keeper.Snapshots(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	return names
}

func TestSnapshotSaveAndDelete(t *testing.T) {
	h := newHarness(t, project)
	if got := h.snapshots(); len(got) != 0 {
		t.Errorf("without a machine: %q", got)
	}
	must(h, "snapshot_save", snapshot("one"))
	h.said("VM not created. Moving on...")

	h.addBox()
	id := h.up().ID()
	if got := h.snapshots(); len(got) != 0 {
		t.Errorf("of a new machine: %q", got)
	}
	before := len(h.vbox.changes())
	must(h, "snapshot_save", snapshot("one"))
	must(h, "snapshot_save", snapshot("two words"))
	want := []string{"snapshot " + id + " take one", "snapshot " + id + " take two words"}
	if ran := h.since(before); !slices.Equal(ran, want) {
		t.Errorf("ran %q, want %q", ran, want)
	}
	if got := h.snapshots(); !slices.Equal(got, []string{"one", "two words"}) {
		t.Errorf("snapshots = %q", got)
	}
	h.said("Snapshot saved!")
	if h.state(id) != "running" {
		t.Errorf("state = %q", h.state(id))
	}

	must(h, "snapshot_delete", snapshot("one"))
	h.said("Snapshot deleted!")
	if got := h.snapshots(); !slices.Equal(got, []string{"two words"}) {
		t.Errorf("snapshots = %q", got)
	}
	if _, err := h.run("snapshot_delete", snapshot("one")); !errors.Is(err, ErrSnapshotNotFound) {
		t.Errorf("delete of a missing snapshot = %v", err)
	}
}

// "snapshot push" is a save, "snapshot pop" a restore that deletes.
func TestSnapshotPushAndPop(t *testing.T) {
	h, id, _ := upIn(t, configured(provisioned), "running")
	must(h, "snapshot_save", snapshot("push_1"))
	before := len(h.vbox.changes())
	must(h, "snapshot_restore", snapshot("push_1", thenGone))

	ran := h.since(before)
	// The machine is turned off, restored, rid of the snapshot and resumed.
	last := -1
	for _, want := range []string{
		"controlvm " + id + " poweroff", "snapshot " + id + " restore push_1",
		"snapshot " + id + " delete push_1", "startvm " + id,
	} {
		i := index(t, ran, want)
		if i <= last {
			t.Errorf("order: %q", ran)
		}
		last = i
	}
	if slices.ContainsFunc(ran, func(l string) bool { return strings.HasPrefix(l, "modifyvm ") }) {
		t.Errorf("a saved state was changed: %q", ran)
	}
	if h.guest.halted != 0 {
		t.Error("the guest was asked to shut down what is thrown away")
	}
	if h.state(id) != "running" || len(h.snapshots()) != 0 {
		t.Errorf("state %q, snapshots %q", h.state(id), h.snapshots())
	}
	h.said("Resuming suspended VM...")
}

func TestRestoreOfAStoppedMachineBootsIt(t *testing.T) {
	h, id, _ := upIn(t, project, "running")
	must(h, "halt")
	must(h, "snapshot_save", snapshot("off"))
	h.up()
	before := len(h.vbox.changes())
	h.write(configured(`config.vm.network "forwarded_port", guest: 80, host: 8080`))
	must(h, "snapshot_restore", snapshot("off"))

	ran := h.since(before)
	restored := index(t, ran, "snapshot "+id+" restore off")
	if index(t, ran, "startvm "+id) < restored || index(t, ran, "modifyvm "+id+" --natpf1") < restored {
		t.Errorf("order: %q", ran)
	}
	if h.state(id) != "running" || !slices.Equal(h.snapshots(), []string{"off"}) {
		t.Errorf("state %q, snapshots %q", h.state(id), h.snapshots())
	}
}

func TestRestoreWithoutStarting(t *testing.T) {
	h, id, _ := upIn(t, project, "running")
	must(h, "snapshot_save", snapshot("live"))
	// Nothing is started, so what could not be started does not matter.
	h.write(configured(`config.vm.base_address = "10.0.2.20"`))
	before := len(h.vbox.changes())
	must(h, "snapshot_restore", snapshot("live", noStart))
	want := []string{"controlvm " + id + " poweroff", "snapshot " + id + " restore live"}
	if ran := h.since(before); !slices.Equal(ran, want) {
		t.Errorf("ran %q, want %q", ran, want)
	}
	if h.state(id) != "saved" {
		t.Errorf("state = %q", h.state(id))
	}
}

func TestRestoreChecksBeforeTheMachineIsStopped(t *testing.T) {
	refused := errors.New("not possible")
	tests := map[string]struct {
		name string
		set  func(h *harness)
		want error
	}{
		"no such snapshot": {"other", func(*harness) {}, ErrSnapshotNotFound},
		"no name":          {"", func(*harness) {}, ErrSnapshotName},
		"unsupported setting": {"live", func(h *harness) {
			h.write(configured(`config.vm.base_address = "10.0.2.20"`))
		}, ErrUnsupported},
		"folders":      {"live", func(h *harness) { h.folders.checkErr = refused }, refused},
		"provisioning": {"live", func(h *harness) { h.provisioning.checkErr = refused }, refused},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			h, id, _ := upIn(t, project, "running")
			must(h, "snapshot_save", snapshot("live"))
			tt.set(h)
			before := len(h.vbox.changes())
			if _, err := h.run("snapshot_restore", snapshot(tt.name)); !errors.Is(err, tt.want) {
				t.Fatalf("restore = %v, want %v", err, tt.want)
			}
			if ran := h.since(before); len(ran) != 0 || h.state(id) != "running" {
				t.Errorf("state %q, ran %q", h.state(id), ran)
			}
		})
	}
}

func TestRestoreThatFailsStartsNothing(t *testing.T) {
	h, id, _ := upIn(t, project, "running")
	must(h, "snapshot_save", snapshot("live"))
	h.vbox.fail["snapshot "+id+" restore"] = &failure{stderr: "VBoxManage: error: disk is gone\n", times: -1}
	before := len(h.vbox.changes())
	_, err := h.run("snapshot_restore", snapshot("live", thenGone))
	if !errors.Is(err, driver.ErrCommand) {
		t.Fatalf("restore = %v", err)
	}
	for _, line := range h.since(before) {
		if strings.HasPrefix(line, "startvm ") || strings.Contains(line, " delete ") {
			t.Errorf("ran %q after the failure", line)
		}
	}
}

func TestSnapshotActionsWithoutAMachine(t *testing.T) {
	h := newHarness(t, project)
	if _, err := h.run("snapshot_restore", snapshot("one")); !errors.Is(err, ErrNoMachine) {
		t.Errorf("restore = %v", err)
	}
	must(h, "snapshot_delete", snapshot("one"))
	h.said("VM not created. Moving on...")
	if ran := h.vbox.changes(); len(ran) != 0 {
		t.Errorf("ran %q", ran)
	}
}

package snapshot

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/test/fakes"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

// running is a project of one machine that is up, and the ID of the machine.
func running(t *testing.T) (*harness.Harness, string) {
	t.Helper()
	h := harness.New(t, harness.Single)
	h.OK(up.Command(h.Registry))
	for id := range h.World.Machines() {
		return h, id
	}
	t.Fatal("no machine")
	return nil, ""
}

func TestSave(t *testing.T) {
	h, id := running(t)
	h.OK(Command(h.Registry), "save", "one")
	h.OK(Command(h.Registry), "save", "default", "two")
	if got := h.World.Snapshots(id); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("snapshots %v", got)
	}

	if _, err := h.Run(Command(h.Registry), "save", "one"); !errors.Is(err, errConflict) {
		t.Errorf("a name in use: %v", err)
	}
	h.OK(Command(h.Registry), "save", "--force", "one")
	if got := h.World.Snapshots(id); !slices.Equal(got, []string{"two", "one"}) {
		t.Errorf("after --force: %v", got)
	}
}

func TestSaveNotCreated(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(Command(h.Registry), "save", "one")
	h.Expect("Machine 'default' has not been created yet")
	if _, ran := h.World.Told("default", "snapshot_save"); ran {
		t.Error("the action ran")
	}
}

func TestSaveEveryMachine(t *testing.T) {
	h := harness.New(t, harness.Multi)
	h.OK(up.Command(h.Registry))
	h.OK(Command(h.Registry), "save", "all")
	for id := range h.World.Machines() {
		if got := h.World.Snapshots(id); !slices.Equal(got, []string{"all"}) {
			t.Errorf("%s: %v", id, got)
		}
	}
}

func TestRestore(t *testing.T) {
	for _, tt := range []struct {
		args  []string
		want  fakes.Told
		state core.StateID
	}{
		{nil, fakes.Told{Snapshot: core.SnapshotRequest{Name: "one"}}, fakes.Running},
		{
			[]string{"--no-start"},
			fakes.Told{Snapshot: core.SnapshotRequest{Name: "one", NoStart: true}},
			fakes.PowerOff,
		},
		{
			[]string{"--provision"},
			fakes.Told{ForceProvision: true, Snapshot: core.SnapshotRequest{Name: "one"}},
			fakes.Running,
		},
		{
			[]string{"--provision-with", "shell"},
			fakes.Told{ForceProvision: true, ProvisionWith: "shell", Snapshot: core.SnapshotRequest{Name: "one"}},
			fakes.Running,
		},
		{
			[]string{"--no-provision"},
			fakes.Told{NoProvision: true, Snapshot: core.SnapshotRequest{Name: "one"}},
			fakes.Running,
		},
	} {
		h, id := running(t)
		h.World.SetSnapshots(id, "one")
		h.OK(Command(h.Registry), append([]string{"restore", "one"}, tt.args...)...)
		if got, _ := h.World.Told("default", "snapshot_restore"); got != tt.want {
			t.Errorf("%v: told %+v", tt.args, got)
		}
		if got := h.World.Machines()[id]; got != tt.state {
			t.Errorf("%v: state %s", tt.args, got)
		}
		if got := h.World.Snapshots(id); !slices.Equal(got, []string{"one"}) {
			t.Errorf("%v: restore must keep the snapshot: %v", tt.args, got)
		}
	}
}

func TestRestoreSaysThatNoStartDoesNotProvision(t *testing.T) {
	h, id := running(t)
	h.World.SetSnapshots(id, "one")
	h.OK(Command(h.Registry), "restore", "--no-start", "--provision", "one")
	h.Expect("no effect with --no-start")
}

func TestMissingSnapshot(t *testing.T) {
	for _, sub := range []string{"restore", "delete"} {
		h, _ := running(t)
		_, err := h.Run(Command(h.Registry), sub, "nope")
		if !errors.Is(err, errNotFound) || !strings.Contains(err.Error(), "`nope`") {
			t.Errorf("%s: %v", sub, err)
		}
		if _, ran := h.World.Told("default", "snapshot_"+sub); ran {
			t.Errorf("%s: the action ran", sub)
		}
	}
}

func TestDelete(t *testing.T) {
	h, id := running(t)
	h.World.SetSnapshots(id, "one", "two")
	h.OK(Command(h.Registry), "delete", "default", "one")
	if got := h.World.Snapshots(id); !slices.Equal(got, []string{"two"}) {
		t.Errorf("snapshots %v", got)
	}
}

func TestList(t *testing.T) {
	h, id := running(t)
	h.OK(Command(h.Registry), "list")
	h.Expect("No snapshots have been taken yet!", "vgo snapshot save")

	h.World.SetSnapshots(id, "one", "two")
	h.OK(Command(h.Registry), "list", "default")
	if got := h.UI.Text("detail"); got != "one\ntwo" {
		t.Errorf("listed %q", got)
	}

	h = harness.New(t, harness.Single)
	h.OK(Command(h.Registry), "list")
	h.Expect("VM not created. Moving on...")
}

func TestPushAndPop(t *testing.T) {
	h, id := running(t)
	h.OK(Command(h.Registry), "push")
	first := h.World.Snapshots(id)
	if len(first) != 1 || !pushed.MatchString(first[0]) {
		t.Fatalf("pushed %v", first)
	}
	// Later names sort after it, and others are not on the stack.
	h.World.SetSnapshots(id, "push_1000000000_5", "push_9999999999_1", "zz", "push_x_1")

	h.OK(Command(h.Registry), "pop")
	want := core.SnapshotRequest{Name: "push_9999999999_1", Delete: true}
	if got, _ := h.World.Told("default", "snapshot_restore"); got.Snapshot != want {
		t.Errorf("told %+v", got)
	}

	h.OK(Command(h.Registry), "pop", "--no-delete", "--no-start")
	want = core.SnapshotRequest{Name: "push_1000000000_5", NoStart: true}
	if got, _ := h.World.Told("default", "snapshot_restore"); got.Snapshot != want {
		t.Errorf("told %+v", got)
	}
	if got := h.World.Snapshots(id); !slices.Equal(got, []string{"push_1000000000_5", "zz", "push_x_1"}) {
		t.Errorf("snapshots %v", got)
	}
}

func TestPopWithoutAPush(t *testing.T) {
	h, id := running(t)
	h.World.SetSnapshots(id, "mine")
	h.OK(Command(h.Registry), "pop")
	h.Expect("No pushed snapshot found!")
	if _, ran := h.World.Told("default", "snapshot_restore"); ran {
		t.Error("something was restored")
	}
}

func TestStackNotCreated(t *testing.T) {
	for _, sub := range []string{"push", "pop"} {
		h := harness.New(t, harness.Single)
		h.OK(Command(h.Registry), sub)
		h.Expect("Not created. Cannot push snapshot state.")
	}
}

func TestProviderWithoutSnapshots(t *testing.T) {
	h, _ := running(t)
	d := h.World.Descriptor("fake")
	inner := d.New
	d.New = func(m core.MachineContext) (core.Provider, error) {
		p, err := inner(m)
		// Only the methods of core.Provider are left.
		return struct{ core.Provider }{p}, err
	}
	r := &plugin.Registry{}
	if err := r.RegisterProvider(d); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"save", "a"}, {"restore", "a"}, {"delete", "a"}, {"list"}, {"push"}, {"pop"},
	} {
		if _, err := h.Run(Command(r), args...); !errors.Is(err, errNotSupported) {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestUsage(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want error
	}{
		{nil, project.ErrInvalidUsage},
		{[]string{"nope"}, project.ErrInvalidUsage},
		{[]string{"save"}, project.ErrInvalidUsage},
		{[]string{"restore"}, project.ErrInvalidUsage},
		{[]string{"delete", "a", "b", "c"}, project.ErrInvalidUsage},
		{[]string{"--force", "save", "a"}, cli.ErrInvalidOptions},
		{[]string{"push", "--force"}, cli.ErrInvalidOptions},
	} {
		h := harness.New(t, harness.Single)
		if _, err := h.Run(Command(h.Registry), tt.args...); !errors.Is(err, tt.want) {
			t.Errorf("%v: %v", tt.args, err)
		}
	}
	for _, args := range [][]string{{"-h"}, {"--help"}, {"save", "-h"}, {"pop", "--help"}, {"list", "-h"}} {
		h := harness.New(t, "")
		h.OK(Command(h.Registry), args...)
		h.Expect("Usage: vgo snapshot")
	}
}

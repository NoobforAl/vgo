// SPDX-License-Identifier: MIT

package driver

import (
	"errors"
	"slices"
	"testing"

	"github.com/NoobforAl/vgo/internal/process"
)

func TestSnapshots(t *testing.T) {
	tree := "SnapshotName=\"base\"\r\n" +
		"SnapshotUUID=\"11111111-1111-1111-1111-111111111111\"\r\n" +
		"SnapshotName-1=\"with \"quotes\"\"\r\n" +
		"SnapshotName-1-1=\"grandchild\"\r\n" +
		"SnapshotName-2=\"sibling\"\r\n" +
		"CurrentSnapshotName=\"sibling\"\r\n" +
		"CurrentSnapshotNode=\"SnapshotName-2\"\r\n"
	tests := []struct {
		name    string
		answers []process.Result
		want    []string
		err     error
	}{
		{"a tree, parents first", []process.Result{out(tree)},
			[]string{"base", `with "quotes"`, "grandchild", "sibling"}, nil},
		// VBoxManage fails to list nothing.
		{"none", []process.Result{{ExitCode: 1, Stdout: []byte("This machine does not have any snapshots\n")}}, nil, nil},
		{"busy once", []process.Result{failed("VBoxManage: error: locked\n"), out("SnapshotName=\"a\"\n")},
			[]string{"a"}, nil},
		{"keeps failing", []process.Result{
			failed("VBoxManage: error: locked\n"), failed("VBoxManage: error: locked\n"),
			failed("VBoxManage: error: locked\n"),
		}, nil, ErrCommand},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, s := open(t, tt.answers...)
			got, err := d.Snapshots(t.Context(), testID)
			if !errors.Is(err, tt.err) || !slices.Equal(got, tt.want) {
				t.Errorf("Snapshots = %q, %v; want %q, %v", got, err, tt.want, tt.err)
			}
			if want := "snapshot " + testID + " list --machinereadable"; s.lines[0] != want {
				t.Errorf("ran %q, want %q", s.lines[0], want)
			}
		})
	}
}

func TestSnapshotCommands(t *testing.T) {
	done := process.Result{Stderr: []byte("0%...10%...50%...100%\n")}
	d, s := open(t, out(""), done, failed("VBoxManage: error: locked\n"), done, out(""))
	var seen []int
	report := func(n int) { seen = append(seen, n) }

	if err := d.TakeSnapshot(t.Context(), testID, "one two"); err != nil {
		t.Fatal(err)
	}
	if err := d.RestoreSnapshot(t.Context(), testID, "one two", report); err != nil {
		t.Fatal(err)
	}
	if want := []int{10, 50, 100}; !slices.Equal(seen, want) {
		t.Errorf("reported %v, want %v", seen, want)
	}
	// A busy VirtualBox is asked again.
	if err := d.DeleteSnapshot(t.Context(), testID, "one two", nil); err != nil {
		t.Fatal(err)
	}
	if err := d.Suspend(t.Context(), testID); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"snapshot " + testID + " take one two",
		"snapshot " + testID + " restore one two",
		"snapshot " + testID + " delete one two",
		"snapshot " + testID + " delete one two",
		"controlvm " + testID + " savestate",
	}
	if !slices.Equal(s.lines, want) {
		t.Errorf("ran %q, want %q", s.lines, want)
	}
}

func TestSnapshotCommandsFail(t *testing.T) {
	gone := failed("VBoxManage: error: Could not find a snapshot\nVBoxManage: error: code VBOX_E_OBJECT_NOT_FOUND\n")
	d, s := open(t, gone)
	if err := d.RestoreSnapshot(t.Context(), testID, "x", nil); !errors.Is(err, ErrCommand) {
		t.Errorf("restore = %v", err)
	}
	// What is not there is not asked for again, and a name is not taken for a
	// machine ID.
	if err := d.DeleteSnapshot(t.Context(), "my machine", "x", nil); !errors.Is(err, ErrInvalidID) {
		t.Errorf("delete = %v", err)
	}
	if len(s.lines) != 1 {
		t.Errorf("ran %q", s.lines)
	}
}

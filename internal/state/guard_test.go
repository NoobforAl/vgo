package state

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// write creates a file and its parents under root.
func write(t *testing.T, root, name string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func tree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		out = append(out, path+" "+d.Type().String())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
}

func TestInspect(t *testing.T) {
	tests := []struct {
		name     string
		files    []string
		dirs     []string
		path     string
		want     Status
		writable bool
	}{
		{name: "absent", path: "d", want: Absent, writable: true},
		{name: "absent with absent parents", path: "a/b/c", want: Absent, writable: true},
		{name: "empty", dirs: []string{"d"}, path: "d", want: Empty, writable: true},
		{name: "owned", files: []string{"d/" + MarkerName, "d/boxes/x"}, path: "d", want: Owned, writable: true},
		{name: "vagrant setup_version", files: []string{"d/setup_version"}, path: "d", want: VagrantState},
		{name: "vagrant rgloader", files: []string{"d/rgloader/loader.rb"}, path: "d", want: VagrantState},
		{name: "vagrant beats marker", files: []string{"d/" + MarkerName, "d/setup_version"}, path: "d", want: VagrantState},
		{name: "foreign", files: []string{"d/notes.txt"}, path: "d", want: Foreign},
		{name: "marker that is a directory", dirs: []string{"d/" + MarkerName}, path: "d", want: Foreign},
		{name: "regular file", files: []string{"d"}, path: "d", want: NotDirectory},
		{name: "below a regular file", files: []string{"d"}, path: "d/sub/deeper", want: NotDirectory},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			for _, d := range tt.dirs {
				if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(d)), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for _, f := range tt.files {
				write(t, root, f)
			}
			before := tree(t, root)
			got, err := Inspect(filepath.Join(root, filepath.FromSlash(tt.path)))
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != tt.want || got.Writable() != tt.writable {
				t.Errorf("got %v writable=%v, want %v writable=%v", got.Status, got.Writable(), tt.want, tt.writable)
			}
			if after := tree(t, root); !slices.Equal(before, after) {
				t.Errorf("Inspect changed the tree:\n%v\n%v", before, after)
			}
		})
	}
}

func TestInspectFollowsSymlinks(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "vagrant/setup_version")
	symlink(t, filepath.Join(root, "vagrant"), filepath.Join(root, "link"))
	symlink(t, "link", filepath.Join(root, "chain"))
	symlink(t, "nowhere", filepath.Join(root, "dangling"))

	tests := []struct {
		path, resolved string
		want           Status
	}{
		{"link", "vagrant", VagrantState},
		{"chain", "vagrant", VagrantState},
		{"chain/new", "vagrant/new", Absent},
		{"dangling", "nowhere", Absent},
		{"dangling/sub", "nowhere/sub", Absent},
	}
	for _, tt := range tests {
		got, err := Inspect(filepath.Join(root, filepath.FromSlash(tt.path)))
		if err != nil {
			t.Fatalf("%s: %v", tt.path, err)
		}
		want := filepath.Join(root, filepath.FromSlash(tt.resolved))
		if got.Status != tt.want || got.Resolved != want {
			t.Errorf("%s: got %v at %s, want %v at %s", tt.path, got.Status, got.Resolved, tt.want, want)
		}
	}
}

func TestInspectSymlinkLoop(t *testing.T) {
	root := t.TempDir()
	symlink(t, "b", filepath.Join(root, "a"))
	symlink(t, "a", filepath.Join(root, "b"))
	got, err := Inspect(filepath.Join(root, "a"))
	if err == nil || got.Writable() {
		t.Fatalf("got %v, err %v; want an error and not writable", got.Status, err)
	}
}

func TestZeroInspectionIsNotWritable(t *testing.T) {
	if (Inspection{}).Writable() {
		t.Fatal("zero Inspection must not be writable")
	}
}

func TestHandWrittenVagrantfileDoesNotMakeAHomeForeign(t *testing.T) {
	dir := t.TempDir()
	add := func(name string, want Status) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := Inspect(dir)
		if err != nil || got.Status != want {
			t.Fatalf("after adding %s: %v %v", name, got.Status, err)
		}
	}
	add("Vagrantfile", Empty)
	add("notes.txt", Foreign)
}

package state

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// Junctions need no special rights on Windows, and Go does not report them as
// symlinks.
func TestInspectFollowsJunctions(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "vagrant/setup_version")
	link := filepath.Join(root, "junction")
	target := filepath.Join(root, "vagrant")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("cannot create a junction: %v: %s", err, out)
	}

	for path, want := range map[string]Status{link: VagrantState, filepath.Join(link, "new"): Absent} {
		got, err := Inspect(path)
		if err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(link, path)
		if err != nil {
			t.Fatal(err)
		}
		if resolved := filepath.Join(target, rel); got.Status != want || got.Resolved != resolved {
			t.Errorf("%s: got %v at %s, want %v at %s", path, got.Status, got.Resolved, want, resolved)
		}
	}
}

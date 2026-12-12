package project_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/command/destroy"
	"github.com/NoobforAl/vgo/internal/command/halt"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/command/provider"
	"github.com/NoobforAl/vgo/internal/command/status"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/test/fakes"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

// elsewhere is a harness whose home stays where it is when the project moves.
func elsewhere(t *testing.T, vagrantfile string) *harness.Harness {
	t.Helper()
	h := harness.New(t, vagrantfile)
	h.Env["VGO_HOME"] = t.TempDir()
	return h
}

func entries(t *testing.T, h *harness.Harness) []state.Entry {
	t.Helper()
	home, err := state.NewHome(h.Platform())
	if err != nil {
		t.Fatal(err)
	}
	all, err := home.Index().List()
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// idOf is the index ID of the machine with the name.
func idOf(t *testing.T, h *harness.Harness, name string) string {
	t.Helper()
	for _, e := range entries(t, h) {
		if e.Name == name {
			return e.ID
		}
	}
	t.Fatalf("the index has no machine %q", name)
	return ""
}

// move renames a directory. A virus scanner can hold it for a moment.
func move(t *testing.T, from, to string) {
	t.Helper()
	var err error
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if err = os.Rename(from, to); err == nil {
			return
		}
	}
	t.Fatal(err)
}

func onlyState(t *testing.T, h *harness.Harness, want core.StateID) {
	t.Helper()
	machines := h.World.Machines()
	if len(machines) != 1 {
		t.Fatalf("machines: %v", machines)
	}
	for _, got := range machines {
		if got != want {
			t.Errorf("the machine is %s, want %s", got, want)
		}
	}
}

func TestIDFromAnyDirectory(t *testing.T) {
	h := elsewhere(t, harness.Single)
	h.OK(up.Command(h.Registry))
	id, root := idOf(t, h, "default"), h.Root
	h.Root = t.TempDir()

	h.OK(status.Command(h.Registry), id[:7])
	h.Expect("running (fake)")
	h.OK(halt.Command(h.Registry), id)
	onlyState(t, h, fakes.PowerOff)
	h.OK(up.Command(h.Registry), id[:12])
	onlyState(t, h, fakes.Running)

	// A name that is no ID still needs a project.
	if _, err := h.Run(status.Command(h.Registry), "default"); !errors.Is(err, load.ErrNoEnvironment) {
		t.Errorf("a name outside a project: %v", err)
	}
	// So does a mix of both.
	if _, err := h.Run(halt.Command(h.Registry), id, "default"); !errors.Is(err, load.ErrNoEnvironment) {
		t.Errorf("an ID and a name outside a project: %v", err)
	}
	onlyState(t, h, fakes.Running)

	h.OK(destroy.Command(h.Registry), "-f", id)
	if got := h.World.Machines(); len(got) != 0 {
		t.Errorf("machines: %v", got)
	}
	if got := entries(t, h); len(got) != 0 {
		t.Errorf("index: %v", got)
	}
	if _, err := os.Stat(filepath.Join(root, ".vgo", "machines", "default")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the machine data is still there: %v", err)
	}
}

func TestIDWithAnotherProvider(t *testing.T) {
	h := elsewhere(t, harness.Single)
	h.OK(up.Command(h.Registry))
	id := idOf(t, h, "default")
	_, err := h.Run(up.Command(h.Registry), "--provider", "other", id)
	if !errors.Is(err, core.ErrActiveDifferentProvider) {
		t.Errorf("error %v", err)
	}
}

func TestOneMachineNamedTwiceActsOnce(t *testing.T) {
	h := elsewhere(t, harness.Single)
	h.OK(up.Command(h.Registry))
	h.OK(halt.Command(h.Registry), "default", idOf(t, h, "default"))
	starts := 0
	for _, m := range h.UI.Messages() {
		if m.Text == "action,halt,start" {
			starts++
		}
	}
	if starts != 1 {
		t.Errorf("halt ran %d times", starts)
	}
}

func TestIDsOfSeveralProjects(t *testing.T) {
	h := elsewhere(t, harness.Single)
	h.OK(up.Command(h.Registry))
	first := idOf(t, h, "default")
	h.Root = t.TempDir()
	h.Write("Vagrantfile", "Vagrant.configure(\"2\") do |c|\n  c.vm.box = \"b\"\n  c.vm.define \"web\"\nend\n")
	h.OK(up.Command(h.Registry))
	second := idOf(t, h, "web")

	h.Root = t.TempDir()
	h.OK(halt.Command(h.Registry), first, second)
	for id, got := range h.World.Machines() {
		if got != fakes.PowerOff {
			t.Errorf("%s is %s", id, got)
		}
	}
	// A command for one machine cannot choose between two projects.
	if _, err := h.Run(provider.Command(h.Registry), first, second); !errors.Is(err, core.ErrMultiVMTargetRequired) {
		t.Errorf("error %v", err)
	}
}

func TestIDOfAProjectThatVanished(t *testing.T) {
	h := elsewhere(t, harness.Single)
	h.OK(up.Command(h.Registry))
	id := idOf(t, h, "default")
	move(t, h.Root, h.Root+"-gone")
	h.Root = t.TempDir()

	_, err := h.Run(status.Command(h.Registry), id)
	if !errors.Is(err, load.ErrNoWorkingDirectory) {
		t.Fatalf("error %v", err)
	}
	if got := entries(t, h); len(got) != 0 {
		t.Errorf("the entry is still there: %v", got)
	}
}

func TestProjectThatMoved(t *testing.T) {
	h := elsewhere(t, harness.Single)
	h.OK(up.Command(h.Registry))
	id, before := idOf(t, h, "default"), h.Root
	h.Root = before + "-moved"
	move(t, before, h.Root)

	h.OK(status.Command(h.Registry))
	h.Expect("This machine used to live in "+before, h.Root)
	if got := entries(t, h); len(got) != 1 || got[0].ID != id || got[0].ProjectDir != h.Root ||
		got[0].DotfileDir != filepath.Join(h.Root, ".vgo") {
		t.Errorf("index: %+v", got)
	}
	// It is said once.
	h.OK(status.Command(h.Registry))
	if strings.Contains(h.UI.Text(), "used to live") {
		t.Errorf("warned again:\n%s", h.UI.Text())
	}
	h.Root = t.TempDir()
	h.OK(halt.Command(h.Registry), id)
	onlyState(t, h, fakes.PowerOff)
}

func TestIDOfADirectoryWithoutItsProjectFile(t *testing.T) {
	h := elsewhere(t, harness.Single)
	h.OK(up.Command(h.Registry))
	id := idOf(t, h, "default")
	if err := os.Remove(filepath.Join(h.Root, "Vagrantfile")); err != nil {
		t.Fatal(err)
	}
	// A project further up must not be taken for it.
	sub := filepath.Join(h.Root, "sub")
	h.Write("sub/keep", "")
	move(t, filepath.Join(h.Root, ".vgo"), filepath.Join(sub, ".vgo"))
	h.Write("Vagrantfile.hcl", "")
	if err := os.Remove(filepath.Join(h.Root, "Vagrantfile.hcl")); err != nil {
		t.Fatal(err)
	}
	h.Root = t.TempDir()

	if _, err := h.Run(halt.Command(h.Registry), id); !errors.Is(err, project.ErrProjectFileGone) {
		t.Errorf("error %v", err)
	}
	if got := entries(t, h); len(got) != 1 {
		t.Errorf("a machine may still be there, the entry must stay: %v", got)
	}
}

func TestIDWhoseDirectoryHoldsAnotherMachine(t *testing.T) {
	h := elsewhere(t, harness.Single)
	h.OK(up.Command(h.Registry))
	old := idOf(t, h, "default")
	// The state directory now belongs to another machine of the same name.
	other := strings.Repeat("ab", 16)
	path := filepath.Join(h.Root, ".vgo", "machines", "default", "fake", "index_uuid")
	if err := os.WriteFile(path, []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	h.Root = t.TempDir()

	_, err := h.Run(destroy.Command(h.Registry), "-f", old)
	if !errors.Is(err, project.ErrStaleEntry) {
		t.Fatalf("error %v", err)
	}
	onlyState(t, h, fakes.Running)
	if slices.ContainsFunc(entries(t, h), func(e state.Entry) bool { return e.ID == old }) {
		t.Error("the stale entry is still there")
	}
}

func TestIDKeepsTheNamesOfItsProject(t *testing.T) {
	h := elsewhere(t, "")
	h.Write("Custom.rb", harness.Single)
	h.Env["VAGRANT_VAGRANTFILE"] = "Custom.rb"
	h.Env["VGO_DOTFILE_PATH"] = ".state"
	h.OK(up.Command(h.Registry))
	id := idOf(t, h, "default")

	// Neither variable is set where the ID is used.
	delete(h.Env, "VAGRANT_VAGRANTFILE")
	delete(h.Env, "VGO_DOTFILE_PATH")
	h.Root = t.TempDir()
	h.Env["VAGRANT_CWD"] = h.Root
	h.OK(halt.Command(h.Registry), id)
	onlyState(t, h, fakes.PowerOff)
}

func TestHexNameThatIsNoID(t *testing.T) {
	h := elsewhere(t, "Vagrant.configure(\"2\") do |c|\n  c.vm.box = \"b\"\n  c.vm.define \"deadbeef1\"\nend\n")
	h.OK(up.Command(h.Registry))
	h.OK(halt.Command(h.Registry), "deadbeef1")
	onlyState(t, h, fakes.PowerOff)
}

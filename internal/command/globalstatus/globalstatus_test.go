package globalstatus

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

// upped is a harness whose home stays when its project is changed.
func upped(t *testing.T, vagrantfile string) *harness.Harness {
	t.Helper()
	h := harness.New(t, vagrantfile)
	h.Env["VGO_HOME"] = t.TempDir()
	h.OK(up.Command(h.Registry))
	return h
}

func names(t *testing.T, h *harness.Harness) []string {
	t.Helper()
	home, err := state.NewHome(h.Platform())
	if err != nil {
		t.Fatal(err)
	}
	entries, err := home.Index().List()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name)
	}
	slices.Sort(out)
	return out
}

func TestEmpty(t *testing.T) {
	h := harness.New(t, "")
	h.OK(Command(h.Registry))
	h.Expect("id       name   provider state  directory", "There are no active vgo environments")
	if !strings.Contains(h.UI.Text("machine"), "metadata,machine-count,0") {
		t.Errorf("records: %s", h.UI.Text("machine"))
	}
}

func TestTable(t *testing.T) {
	h := upped(t, harness.Single)
	root := h.Root
	// It works from any directory.
	h.Root = t.TempDir()
	h.OK(Command(h.Registry))

	home, err := state.NewHome(h.Platform())
	if err != nil {
		t.Fatal(err)
	}
	entries, err := home.Index().List()
	if err != nil || len(entries) != 1 {
		t.Fatalf("index %v, %v", entries, err)
	}
	id := entries[0].ID[:7]
	h.Expect(id+"  default fake     running "+root, "vgo global-status --prune", "vgo destroy 1a2b3c4d")

	var records []string
	for _, m := range h.UI.Messages() {
		if m.Kind == "machine" {
			records = append(records, m.Target+":"+m.Text)
		}
	}
	want := []string{
		":metadata,machine-count,1",
		"default:machine-id," + id,
		"default:provider-name,fake",
		"default:machine-home," + root,
		"default:state,running",
	}
	if !slices.Equal(records, want) {
		t.Errorf("records %q", records)
	}
}

func TestWithoutPruneNothingIsRemoved(t *testing.T) {
	h := upped(t, harness.Single)
	for id := range h.World.Machines() {
		h.World.Set(id, core.StateNotCreated)
	}
	h.OK(Command(h.Registry))
	if got := names(t, h); len(got) != 1 {
		t.Errorf("index %v", got)
	}
}

func TestPrune(t *testing.T) {
	for _, tt := range []struct {
		name  string
		spoil func(t *testing.T, h *harness.Harness)
	}{
		{"the machine was removed behind vgo", func(_ *testing.T, h *harness.Harness) {
			for id := range h.World.Machines() {
				h.World.Set(id, core.StateNotCreated)
			}
		}},
		{"the directory is gone", func(_ *testing.T, h *harness.Harness) {
			h.Root = filepath.Join(h.Root, "nowhere")
			change(h, func(e *state.Entry) { e.ProjectDir = h.Root })
		}},
		{"the state directory is gone", func(t *testing.T, h *harness.Harness) {
			if err := os.RemoveAll(filepath.Join(h.Root, ".vgo", "machines")); err != nil {
				t.Fatal(err)
			}
		}},
		{"the machine is no longer configured", func(_ *testing.T, h *harness.Harness) {
			h.Write("Vagrantfile", "Vagrant.configure(\"2\") do |c|\n  c.vm.box = \"b\"\n  c.vm.define \"web\"\nend\n")
		}},
		{"another machine has its place", func(t *testing.T, h *harness.Harness) {
			path := filepath.Join(h.Root, ".vgo", "machines", "default", "fake", "index_uuid")
			if err := os.WriteFile(path, []byte(strings.Repeat("ab", 16)), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		h := upped(t, harness.Single)
		tt.spoil(t, h)
		h.OK(Command(h.Registry), "--prune")
		if got := names(t, h); len(got) != 0 {
			t.Errorf("%s: index still has %v\n%s", tt.name, got, h.UI.Text())
		}
		h.Expect("There are no active vgo environments")
	}
}

func TestPruneKeepsWhatIsThere(t *testing.T) {
	h := upped(t, harness.Multi)
	h.Root = t.TempDir()
	h.OK(Command(h.Registry), "--prune")
	if got := names(t, h); !slices.Equal(got, []string{"db", "web1"}) {
		t.Errorf("index %v\n%s", got, h.UI.Text())
	}
}

// What cannot be checked may still have a machine behind it.
func TestPruneKeepsWhatItCannotCheck(t *testing.T) {
	for _, tt := range []struct {
		name  string
		spoil func(t *testing.T, h *harness.Harness)
	}{
		{"a broken Vagrantfile", func(_ *testing.T, h *harness.Harness) {
			h.Write("Vagrantfile", "Vagrant.configure(\"2\") do |c|\n")
		}},
		{"no Vagrantfile", func(t *testing.T, h *harness.Harness) {
			if err := os.Remove(filepath.Join(h.Root, "Vagrantfile")); err != nil {
				t.Fatal(err)
			}
		}},
		{"an unknown provider", func(t *testing.T, h *harness.Harness) {
			from := filepath.Join(h.Root, ".vgo", "machines", "default", "fake")
			to := filepath.Join(h.Root, ".vgo", "machines", "default", "gone")
			if err := os.CopyFS(to, os.DirFS(from)); err != nil {
				t.Fatal(err)
			}
			change(h, func(e *state.Entry) { e.Provider = "gone" })
		}},
	} {
		h := upped(t, harness.Single)
		tt.spoil(t, h)
		h.OK(Command(h.Registry), "--prune")
		if got := names(t, h); len(got) != 1 {
			t.Errorf("%s: index %v", tt.name, got)
		}
		h.Expect("so it was kept")
	}
}

func TestArguments(t *testing.T) {
	h := harness.New(t, "")
	if _, err := h.Run(Command(h.Registry), "default"); !errors.Is(err, cli.ErrInvalidOptions) {
		t.Errorf("error %v", err)
	}
}

// change edits the only entry of the index.
func change(h *harness.Harness, edit func(*state.Entry)) {
	home, err := state.NewHome(h.Platform())
	if err != nil {
		panic(err)
	}
	entries, err := home.Index().List()
	if err != nil || len(entries) != 1 {
		panic(err)
	}
	edit(&entries[0])
	if _, err := home.Index().Set(context.Background(), entries[0]); err != nil {
		panic(err)
	}
}

package box

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

// machineOf makes a project whose machine "default" exists with the provider
// "fake" and records that it was made from the box.
func machineOf(t *testing.T, meta core.BoxMeta) *harness.Harness {
	t.Helper()
	h := harness.New(t, nameConfig)
	h.OK(up.Command(h.Registry))
	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	h.Write(filepath.Join(".vgo", "machines", "default", "fake", core.BoxMetaFile), string(data))
	return h
}

// install adds version 1.0 and then 2.0 of the box "org/name" from a catalog.
func install(t *testing.T, h *harness.Harness, latest bool) {
	t.Helper()
	versions := []string{"1.0"}
	h.Env["VAGRANT_SERVER_URL"] = catalog(t, &versions).URL
	h.OK(Command(), "add", "org/name")
	versions = append(versions, "2.0")
	if latest {
		h.OK(Command(), "add", "org/name")
	}
}

const nameConfig = `Vagrant.configure("2") do |c|
  c.vm.box = "org/name"
end
`

// The catalog names no architecture, so the boxes are stored without one.
var first = core.BoxMeta{Name: "org/name", Version: "1.0", Provider: "virtualbox"}

func installed(t *testing.T, h *harness.Harness, version string) bool {
	t.Helper()
	h.OK(Command(), "list")
	return strings.Contains(h.UI.Text(), "virtualbox, "+version)
}

func TestRemoveAsksAboutABoxInUse(t *testing.T) {
	for _, tt := range []struct {
		name    string
		args    []string
		answers []string
		asked   int
		kept    bool
	}{
		{"declined by default", nil, []string{""}, 1, true},
		{"declined", nil, []string{"n"}, 1, true},
		{"only y agrees", nil, []string{"yes"}, 1, true},
		{"agreed", nil, []string{"y"}, 1, false},
		{"forced", []string{"-f"}, nil, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := machineOf(t, first)
			install(t, h, false)
			h.Answers = tt.answers
			h.OK(Command(), append([]string{"remove", "org/name"}, tt.args...)...)
			questions := h.Questions()
			if len(questions) != tt.asked {
				t.Fatalf("asked %q", questions)
			}
			if tt.asked == 1 {
				for _, part := range []string{"Box 'org/name' (v1.0)", "still be in use", "default (ID: ", "[y/N]"} {
					if !strings.Contains(questions[0], part) {
						t.Errorf("no %q in the question:\n%s", part, questions[0])
					}
				}
			}
			if got := installed(t, h, "1.0"); got != tt.kept {
				t.Errorf("kept = %v, want %v", got, tt.kept)
			}
		})
	}
}

func TestRemoveWithoutTerminal(t *testing.T) {
	h := machineOf(t, first)
	install(t, h, false)
	h.NoTTY = true
	if code, err := h.Run(Command(), "remove", "org/name"); code != 1 || err == nil {
		t.Fatal(code, err)
	}
	h.NoTTY = false
	if !installed(t, h, "1.0") {
		t.Error("removed without an answer")
	}
}

func TestUnusedBoxIsNotAskedAbout(t *testing.T) {
	// The machine was made from another version and another architecture.
	for _, meta := range []core.BoxMeta{
		{Name: "org/name", Version: "9.0", Provider: "virtualbox", Architecture: "amd64"},
		{Name: "org/name", Version: "1.0", Provider: "virtualbox", Architecture: "arm64"},
	} {
		h := machineOf(t, meta)
		install(t, h, false)
		h.OK(Command(), "remove", "org/name")
		if len(h.Questions()) != 0 {
			t.Errorf("%+v: asked %q", meta, h.Questions())
		}
	}
}

func TestGoneMachineDoesNotUseABox(t *testing.T) {
	h := machineOf(t, first)
	install(t, h, false)
	// The state of the project is gone, but the index still names the machine.
	h.Env["VGO_DOTFILE_PATH"] = "elsewhere"
	h.Write(filepath.Join(".vgo", "machines", "default", "fake", "id"), "")
	h.OK(Command(), "remove", "org/name")
	if len(h.Questions()) != 0 {
		t.Errorf("asked %q", h.Questions())
	}
}

func TestPruneBoxInUse(t *testing.T) {
	for _, tt := range []struct {
		args    []string
		answers []string
		asked   int
		kept    bool
	}{
		{nil, []string{"n"}, 1, true},
		{nil, []string{"y"}, 1, false},
		{[]string{"--force"}, nil, 0, false},
		{[]string{"--keep-active-boxes"}, nil, 0, true},
		{[]string{"-f", "-k"}, nil, 0, true},
	} {
		h := machineOf(t, first)
		install(t, h, true)
		h.Answers = tt.answers
		h.OK(Command(), append([]string{"prune"}, tt.args...)...)
		if got := len(h.Questions()); got != tt.asked {
			t.Errorf("%v: asked %d times", tt.args, got)
		}
		if got := installed(t, h, "1.0"); got != tt.kept {
			t.Errorf("%v: kept = %v, want %v", tt.args, got, tt.kept)
		}
		if !installed(t, h, "2.0") {
			t.Errorf("%v: the newest box is gone", tt.args)
		}
	}
}

func TestOutdatedUsesTheBoxOfTheMachine(t *testing.T) {
	h := machineOf(t, first)
	install(t, h, true)
	// 2.0 is installed, but the machine was made from 1.0.
	h.OK(Command(), "outdated")
	h.Expect("'org/name' for 'virtualbox' is outdated! Current: 1.0. Latest: 2.0")
	h.OK(Command(), "update", "default")
	h.Expect("Latest installed version: 1.0", "Box 'org/name' (v2.0) is already installed.")

	h.Write(filepath.Join(".vgo", "machines", "default", "fake", core.BoxMetaFile),
		`{"name":"org/name","version":"0.5","provider":"virtualbox"}`)
	h.OK(Command(), "outdated")
	h.Expect("'org/name' (v0.5) for the provider 'virtualbox' that this machine was made from is not installed.")
}

func TestOutdatedUsesTheProviderOfTheMachine(t *testing.T) {
	h := harness.New(t, nameConfig)
	install(t, h, false)
	h.OK(Command(), "outdated")
	h.Expect("'org/name' for 'virtualbox' is outdated!")

	// Once it exists, its provider counts, not the default one.
	h.OK(up.Command(h.Registry))
	h.OK(Command(), "outdated")
	h.Expect("The box 'org/name' is not installed for the provider 'fake'.")
	if _, err := h.Run(Command(), "update", "--provider", "virtualbox"); !errors.Is(err, core.ErrActiveDifferentProvider) {
		t.Errorf("got %v", err)
	}
}

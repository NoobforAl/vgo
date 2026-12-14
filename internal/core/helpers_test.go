package core_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
	"github.com/NoobforAl/vgo/test/fakes"
)

const single = `Vagrant.configure("2") do |c|
  c.vm.box = "b"
end
`

const multi = `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.define "web1"
  c.vm.define "db", primary: true
  c.vm.define "web2", autostart: false
end
`

type fixture struct {
	t         *testing.T
	root      string
	env       map[string]string
	world     *fakes.World
	registry  *plugin.Registry
	ui        *uitest.Recorder
	interrupt chan struct{}
	scrubber  *secrets.Scrubber
	runner    process.Runner // of triggers
}

// newFixture makes a project in a temporary directory. Without descriptors the
// provider "fake" is registered.
func newFixture(t *testing.T, vagrantfile string, providers ...core.ProviderDescriptor) *fixture {
	t.Helper()
	root := t.TempDir()
	t.Cleanup(func() { removeAll(t, root) })
	f := &fixture{
		t:         t,
		root:      root,
		env:       map[string]string{"VGO_HOME": filepath.Join(root, "home")},
		world:     &fakes.World{},
		registry:  &plugin.Registry{},
		ui:        &uitest.Recorder{},
		interrupt: make(chan struct{}),
		scrubber:  &secrets.Scrubber{},
	}
	if err := os.WriteFile(filepath.Join(root, "Vagrantfile"), []byte(vagrantfile), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(providers) == 0 {
		providers = []core.ProviderDescriptor{f.world.Descriptor("fake")}
	}
	for _, d := range providers {
		f.register(d)
	}
	return f
}

// removeAll empties the directory of a test. On Windows a virus scanner can keep
// a deleted file in its directory for a moment, which the cleanup of TempDir
// does not wait for.
func removeAll(t *testing.T, dir string) {
	var err error
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if err = os.RemoveAll(dir); err == nil {
			return
		}
	}
	t.Errorf("remove the test directory: %v", err)
}

func (f *fixture) register(d core.ProviderDescriptor) {
	f.t.Helper()
	if err := f.registry.RegisterProvider(d); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) platform() platform.Platform {
	return platform.Platform{
		OS:          runtime.GOOS,
		LookupEnv:   func(k string) (string, bool) { v, ok := f.env[k]; return v, ok },
		UserHomeDir: func() (string, error) { return filepath.Join(f.root, "user"), nil },
		Getwd:       func() (string, error) { return f.root, nil },
	}
}

// open returns a new environment of the project, as another run of vgo would.
func (f *fixture) open() *core.Environment {
	f.t.Helper()
	p := f.platform()
	loaded, err := load.Load(p, config.PluginTypes{})
	if err != nil {
		f.t.Fatal(err)
	}
	home, err := state.NewHome(p)
	if err != nil {
		f.t.Fatal(err)
	}
	project, err := state.NewProject(p, loaded.Root)
	if err != nil {
		f.t.Fatal(err)
	}
	e, err := core.NewEnvironment(core.Options{
		Project: loaded, Home: home, State: project, Registry: f.registry,
		UI: f.ui, Platform: p, Interrupt: f.interrupt, Scrubber: f.scrubber, Runner: f.runner,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return e
}

func (f *fixture) machine(e *core.Environment, name string) *core.Machine {
	f.t.Helper()
	m, err := e.Machine(f.t.Context(), name, "")
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

func (f *fixture) do(m *core.Machine, name string) {
	f.t.Helper()
	if err := m.Action(f.t.Context(), actionName(name)); err != nil {
		f.t.Fatalf("%s: %v", name, err)
	}
}

func (f *fixture) index() []state.Entry {
	f.t.Helper()
	home, err := state.NewHome(f.platform())
	if err != nil {
		f.t.Fatal(err)
	}
	entries, err := home.Index().List()
	if err != nil {
		f.t.Fatal(err)
	}
	return entries
}

// tree lists every file of the fixture.
func (f *fixture) tree() []string {
	f.t.Helper()
	var out []string
	err := filepath.WalkDir(f.root, func(path string, _ fs.DirEntry, err error) error {
		out = append(out, path)
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) log() string { return strings.Join(f.world.Log("default"), ", ") }

// assertState checks that the ID, the data directory, the index and the
// provider all say the same: the machine does not exist, or it is in want.
func (f *fixture) assertState(m *core.Machine, want core.StateID) {
	f.t.Helper()
	st, err := m.State(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	if st.ID != want {
		f.t.Fatalf("state %q, want %q", st.ID, want)
	}
	entries := slices.DeleteFunc(f.index(), func(e state.Entry) bool { return e.Name != m.Name() })

	if want == core.StateNotCreated {
		if m.ID() != "" || m.IndexID() != "" {
			f.t.Errorf("ID %q, index ID %q after removal", m.ID(), m.IndexID())
		}
		if _, err := os.Stat(m.Data().Dir()); !errors.Is(err, fs.ErrNotExist) {
			f.t.Errorf("the data directory is still there: %v", err)
		}
		if len(entries) != 0 {
			f.t.Errorf("index entries after removal: %+v", entries)
		}
		if n := len(f.world.Machines()); n != 0 {
			f.t.Errorf("%d machines left", n)
		}
		return
	}

	if got := f.world.Machines()[m.ID()]; got != want {
		f.t.Errorf("the provider has %q under %q, want %q", got, m.ID(), want)
	}
	stored, err := m.Data().ID()
	if err != nil || stored != m.ID() {
		f.t.Errorf("stored ID %q, %v; want %q", stored, err, m.ID())
	}
	uuid, err := m.Data().ReadFile("index_uuid")
	if err != nil {
		f.t.Fatal(err)
	}
	if len(entries) != 1 {
		f.t.Fatalf("index entries: %+v", entries)
	}
	e := entries[0]
	if e.ID != string(uuid) || e.ID != m.IndexID() || e.State != st.Short || e.Provider != m.ProviderName() ||
		e.ProjectDir != f.root || e.DotfileDir != filepath.Join(f.root, ".vgo") || e.VagrantfileName != "Vagrantfile" {
		f.t.Errorf("index entry %+v; index_uuid %q, state %q", e, uuid, st.Short)
	}
}

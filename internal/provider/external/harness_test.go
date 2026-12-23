package external

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/internal/pluginstore"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/syncedfolder"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

// kinds are the providers of the test plugin as its record has them.
var kinds = []pluginstore.InstalledProvider{
	{Plugin: "tester", Provider: pluginproto.Provider{Type: "full", Suspend: true, Snapshots: true, Ports: true}},
	{Plugin: "tester", Provider: pluginproto.Provider{Type: "boxed", BoxFormats: []string{"virtualbox", "boxed"}}},
}

// The states as vgo shows them.
const (
	running   core.StateID = "running"
	stopped   core.StateID = "stopped"
	suspended core.StateID = "suspended"
)

// guest stands for the system inside the machine and the SSH connection to it.
type guest struct {
	h *harness

	mu      sync.Mutex
	unready bool
	failure error // of detecting the system
	did     []string
	login   core.SSHInfo
	info    func(context.Context) (*core.SSHInfo, error)
}

func (g *guest) note(what string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.did = append(g.did, what)
}

func (g *guest) connect(_ core.MachineContext, info func(context.Context) (*core.SSHInfo, error)) (core.Communicator, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.info = info
	return communicator{g}, nil
}

type communicator struct{ g *guest }

func (c communicator) Ready(ctx context.Context) (bool, error) {
	c.g.mu.Lock()
	unready, info := c.g.unready, c.g.info
	c.g.mu.Unlock()
	if unready {
		return false, nil
	}
	got, err := info(ctx)
	if err != nil || got == nil {
		return false, err
	}
	c.g.mu.Lock()
	defer c.g.mu.Unlock()
	c.g.login = *got
	return true, nil
}

func (c communicator) WaitReady(ctx context.Context) error {
	ready, err := c.Ready(ctx)
	if err != nil || ready {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

func (c communicator) Execute(context.Context, core.GuestCommand) (int, error) { return 0, nil }
func (c communicator) Upload(context.Context, string, string) error            { return nil }
func (c communicator) Download(context.Context, string, string) error          { return nil }
func (c communicator) Close() error                                            { return nil }

type linux struct{ g *guest }

func (l linux) Name() string                                                     { return "linux" }
func (l linux) Halt(context.Context, core.Communicator) error                    { return errors.New("not asked for") }
func (l linux) InsertPublicKey(context.Context, core.Communicator, string) error { return nil }
func (l linux) RemovePublicKey(context.Context, core.Communicator, string) error { return nil }

func (l linux) SetHostname(_ context.Context, _ core.Communicator, name string) error {
	l.g.note("hostname " + name)
	return nil
}

type folders struct {
	cleanErr error // why Cleanup fails
	g        *guest
	noType   bool // nothing can set up a folder that names no type
}

func (f *folders) Cleanup(context.Context, core.MachineContext) error { return f.cleanErr }

func (f *folders) Check(m core.MachineContext) error {
	for _, folder := range m.Config().VM.SyncedFolders {
		if f.noType && !folder.Disabled.V && folder.Type.V == "" {
			return syncedfolder.ErrNoDefaultType.With("folder", folder.Name).With("types", "rsync")
		}
	}
	return nil
}

func (f *folders) Prepare(_ context.Context, _ core.MachineContext, host core.SharedFolderHost) error {
	if host != nil {
		return errors.New("a plugin has no shared folders to give")
	}
	return nil
}

func (f *folders) Enable(context.Context, core.FolderTarget) error {
	f.g.note("folders")
	return nil
}

type provisioning struct {
	g   *guest
	err error
}

func (p *provisioning) Check(context.Context, core.MachineContext, core.ProvisionRequest) error {
	return nil
}

func (p *provisioning) Run(context.Context, core.ProvisionTarget, core.ProvisionRequest) error {
	p.g.note("provision")
	return p.err
}

type harness struct {
	t            *testing.T
	world        world
	project      string
	provider     string
	home         *state.Home
	boxes        *box.Store
	guest        *guest
	folders      *folders
	provisioning *provisioning
	ui           *uitest.Recorder
	env          map[string]string
	interrupt    chan struct{}
	// limits replace the times a call may take.
	ask, work time.Duration
}

// tempDir is t.TempDir with a removal that waits for Windows to let go of files.
func tempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() {
		err := os.RemoveAll(dir)
		for range 200 {
			if err == nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
			err = os.RemoveAll(dir)
		}
		t.Error(err)
	})
	return dir
}

// newHarness makes a project whose machine is of the provider, with these lines
// in its Vagrantfile.
func newHarness(t *testing.T, provider, lines string) *harness {
	t.Helper()
	t.Parallel()
	dir := tempDir(t)
	h := &harness{
		t: t, world: newWorld(t), project: filepath.Join(dir, "project"), provider: provider, ui: &uitest.Recorder{},
		env: map[string]string{"VGO_HOME": filepath.Join(dir, "home")}, ask: 30 * time.Second, work: 30 * time.Second,
	}
	h.guest = &guest{h: h}
	h.folders = &folders{g: h.guest}
	h.provisioning = &provisioning{g: h.guest}
	if err := os.MkdirAll(h.project, 0o750); err != nil {
		t.Fatal(err)
	}
	h.write(lines)
	home, err := state.NewHome(h.platform())
	if err != nil {
		t.Fatal(err)
	}
	h.home = home
	h.boxes = box.New(box.Options{Home: home, Platform: h.platform()})
	return h
}

func (h *harness) write(lines string) {
	h.t.Helper()
	text := "Vagrant.configure(\"2\") do |config|\n" + lines + "\nend\n"
	if err := os.WriteFile(filepath.Join(h.project, "Vagrantfile"), []byte(text), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) platform() platform.Platform {
	return platform.Platform{
		OS: "linux", Arch: "amd64",
		LookupEnv:   func(k string) (string, bool) { v, ok := h.env[k]; return v, ok },
		UserHomeDir: func() (string, error) { return filepath.Join(h.project, ".."), nil },
		Getwd:       func() (string, error) { return h.project, nil },
		DiskFree:    func(string) (uint64, error) { return 1 << 40, nil },
	}
}

// addBox installs "test/box" in the format "virtualbox".
func (h *harness) addBox() {
	h.t.Helper()
	path := filepath.Join(h.t.TempDir(), "test.box")
	f, err := os.Create(path)
	if err != nil {
		h.t.Fatal(err)
	}
	z := gzip.NewWriter(f)
	w := tar.NewWriter(z)
	content := `{"provider":"virtualbox"}`
	err = w.WriteHeader(&tar.Header{Name: "metadata.json", Mode: 0o600, Size: int64(len(content)), Typeflag: tar.TypeReg})
	if err == nil {
		_, err = w.Write([]byte(content))
	}
	if err = errors.Join(err, w.Close(), z.Close(), f.Close()); err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.home.Ensure("tmp"); err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.boxes.Add(h.t.Context(), box.AddRequest{Sources: []string{path}, Name: "test/box"}); err != nil {
		h.t.Fatal(err)
	}
}

// machine loads the project again, as a new run of vgo does. The plugins it
// started have ended when done returns.
func (h *harness) machine() (_ *core.Machine, done func()) {
	h.t.Helper()
	p := h.platform()
	var types config.PluginTypes
	for _, k := range kinds {
		types.Providers = append(types.Providers, config.PluginProvider{Name: k.Type, BoxFormats: k.BoxFormats})
	}
	loaded, err := load.Load(p, types)
	if err != nil {
		h.t.Fatal(err)
	}
	project, err := state.NewProject(p, loaded.Root)
	if err != nil {
		h.t.Fatal(err)
	}
	providers := New(Options{
		Platform: p, Home: h.home, Boxes: h.boxes, Start: startPlugin(h.world),
		Connect: h.guest.connect,
		DetectGuest: func(context.Context, core.Communicator, string) (core.Guest, error) {
			return linux{h.guest}, h.guest.failure
		},
		SecureAccess: func(context.Context, core.MachineContext, core.Communicator, core.Guest) error {
			h.guest.note("secure")
			return nil
		},
		InsecureKeys: func() ([]string, error) { return []string{"insecure"}, nil },
		Folders:      h.folders, Provisioning: h.provisioning,
		poll: 20 * time.Millisecond, ask: h.ask, work: h.work,
	})
	registry := &plugin.Registry{}
	for _, k := range kinds {
		if err := registry.RegisterProvider(providers.Descriptor(k)); err != nil {
			h.t.Fatal(err)
		}
	}
	environment, err := core.NewEnvironment(core.Options{
		Project: loaded, Home: h.home, State: project, Registry: registry, UI: h.ui, Platform: p, Interrupt: h.interrupt,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	m, err := environment.Machine(h.t.Context(), "default", h.provider)
	if err != nil {
		h.t.Fatal(err)
	}
	return m, providers.Close
}

// run runs an action in a new run of vgo.
func (h *harness) run(name action.Name, settings ...func(*action.Run)) error {
	h.t.Helper()
	m, done := h.machine()
	defer done()
	return m.Action(h.t.Context(), name, settings...)
}

func (h *harness) do(name action.Name, settings ...func(*action.Run)) {
	h.t.Helper()
	if err := h.run(name, settings...); err != nil {
		h.t.Fatalf("%s: %v\n%s", name, err, h.ui.Text())
	}
}

// state is what a new run of vgo says about the machine, and its ID.
func (h *harness) state() (core.StateID, string) {
	h.t.Helper()
	m, done := h.machine()
	defer done()
	st, err := m.State(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	return st.ID, m.ID()
}

// nothingLeft fails unless neither the plugin nor vgo has a machine.
func (h *harness) nothingLeft() {
	h.t.Helper()
	if left := h.world.machines(h.t); len(left) != 0 {
		h.t.Errorf("the plugin still has %q", left)
	}
	if st, id := h.state(); st != core.StateNotCreated || id != "" {
		h.t.Errorf("vgo has the machine %q, which is %q", id, st)
	}
	dir := filepath.Join(h.project, ".vgo", "machines", "default", h.provider)
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		h.t.Errorf("the data directory is still there: %v", err)
	}
	entries, err := h.home.Index().List()
	if err != nil || len(entries) != 0 {
		h.t.Errorf("the index has %v, %v", entries, err)
	}
}

// took returns what was done in the guest and starts over.
func (g *guest) took() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := g.did
	g.did = nil
	return out
}

// SPDX-License-Identifier: MIT

package libvirt

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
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
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/syncedfolder"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

const basic = "Vagrant.configure(\"2\") do |config|\n  config.vm.box = \"test/box\"\nend\n"

// vagrantfile is the basic one with more lines.
func vagrantfile(lines ...string) string {
	return "Vagrant.configure(\"2\") do |config|\n  config.vm.box = \"test/box\"\n" +
		strings.Join(lines, "\n") + "\nend\n"
}

// took returns what was noted and starts over.
func (f *fakeLibvirt) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.notes
	f.notes = nil
	return out
}

// guest stands for the system inside the machine and the SSH connection to it.
type guest struct {
	h *harness

	mu       sync.Mutex
	unready  bool
	logins   []core.SSHInfo
	networks []core.GuestNetwork // what the guest was to set up
	info     func(context.Context) (*core.SSHInfo, error)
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
	c.g.logins = append(c.g.logins, *got)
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

func (g *guest) detect(context.Context, core.Communicator, string) (core.Guest, error) {
	return linux{g}, nil
}

func (g *guest) secure(context.Context, core.MachineContext, core.Communicator, core.Guest) error {
	g.h.host.note("secure")
	return nil
}

type linux struct{ g *guest }

func (l linux) Name() string { return "linux" }

func (l linux) Halt(context.Context, core.Communicator) error {
	l.g.h.host.mu.Lock()
	defer l.g.h.host.mu.Unlock()
	l.g.h.host.notes = append(l.g.h.host.notes, "guest halt")
	for _, d := range l.g.h.host.domains {
		d.state = "shut off"
	}
	return nil
}

func (l linux) InsertPublicKey(context.Context, core.Communicator, string) error { return nil }
func (l linux) RemovePublicKey(context.Context, core.Communicator, string) error { return nil }

func (l linux) SetHostname(_ context.Context, _ core.Communicator, name string) error {
	l.g.h.host.note("guest hostname " + name)
	return nil
}

func (l linux) ConfigureNetworks(_ context.Context, _ core.Communicator, networks []core.GuestNetwork) error {
	l.g.networks = networks
	return nil
}

type folders struct {
	cleanErr error // why Cleanup fails
	h        *harness
	// noType says that nothing can set up a folder that names no type, as on a
	// computer without rsync.
	noType  bool
	enabled []string // the folders the guest was to get
}

func enabledFolders(m core.MachineContext) []*config.SyncedFolder {
	var out []*config.SyncedFolder
	for _, f := range m.Config().VM.SyncedFolders {
		if !f.Disabled.V {
			out = append(out, f)
		}
	}
	return out
}

func (f *folders) Cleanup(context.Context, core.MachineContext) error { return f.cleanErr }

func (f *folders) Check(m core.MachineContext) error {
	for _, folder := range enabledFolders(m) {
		if f.noType && folder.Type.V == "" {
			return syncedfolder.ErrNoDefaultType.With("folder", folder.Name).With("types", "virtualbox, rsync")
		}
	}
	return nil
}

func (f *folders) Prepare(_ context.Context, _ core.MachineContext, host core.SharedFolderHost) error {
	if host != nil {
		return errors.New("libvirt has no shared folders to give")
	}
	f.h.host.note("folders prepare")
	return nil
}

func (f *folders) Enable(_ context.Context, t core.FolderTarget) error {
	for _, folder := range enabledFolders(t.Machine) {
		f.enabled = append(f.enabled, folder.Name)
	}
	f.h.host.note("folders enable")
	return nil
}

type provisioning struct {
	h        *harness
	requests []core.ProvisionRequest
}

func (p *provisioning) Check(context.Context, core.MachineContext, core.ProvisionRequest) error {
	return nil
}

func (p *provisioning) Run(_ context.Context, _ core.ProvisionTarget, req core.ProvisionRequest) error {
	p.h.host.note("provision")
	p.requests = append(p.requests, req)
	return nil
}

type harness struct {
	t       *testing.T
	project string
	name    string // of the machine to act on
	home    *state.Home
	boxes   *box.Store
	host    *fakeLibvirt
	guest   *guest
	ui      *uitest.Recorder
	env     map[string]string
	uuids   int
	subnets []netip.Prefix

	clockMu sync.Mutex
	clock   time.Time

	folders      *folders
	provisioning *provisioning
}

// tempDir is t.TempDir with a removal that waits for Windows to let go of files.
func tempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() {
		err := os.RemoveAll(dir)
		for range 100 {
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

func newHarness(t *testing.T, vagrantfile string) *harness {
	t.Helper()
	return newHarnessIn(t, "my project", vagrantfile)
}

func newHarnessIn(t *testing.T, project, vagrantfile string) *harness {
	t.Helper()
	dir := tempDir(t)
	h := &harness{
		name: "default",
		t:    t, project: filepath.Join(dir, project), ui: &uitest.Recorder{},
		clock: time.Unix(1_700_000_000, 0),
		env:   map[string]string{"VGO_HOME": filepath.Join(dir, "home")},
		host:  newFake(),
	}
	h.guest = &guest{h: h}
	h.folders = &folders{h: h}
	h.provisioning = &provisioning{h: h}
	if err := os.MkdirAll(h.project, 0o750); err != nil {
		t.Fatal(err)
	}
	h.write(vagrantfile)
	home, err := state.NewHome(h.platform())
	if err != nil {
		t.Fatal(err)
	}
	h.home = home
	h.boxes = box.New(box.Options{Home: home, Platform: h.platform()})
	return h
}

func (h *harness) write(vagrantfile string) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.project, "Vagrantfile"), []byte(vagrantfile), 0o600); err != nil {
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
		IsAdmin:     func() (bool, error) { return false, nil },
		CPUs:        func() int { return 4 },
		Memory:      func() (uint64, uint64, error) { return 4096 << 20, 8192 << 20, nil },
	}
}

// qcow returns the start of a qcow2 image of the capacity.
func qcow(capacity uint64, change ...func([]byte)) string {
	h := make([]byte, 512)
	binary.BigEndian.PutUint32(h[0:], qcowMagic)
	binary.BigEndian.PutUint32(h[4:], 3)
	binary.BigEndian.PutUint64(h[24:], capacity)
	for _, f := range change {
		f(h)
	}
	return string(h)
}

const capacity = 1 << 30

func defaultBox() map[string]string {
	return map[string]string{
		"metadata.json": `{"provider":"libvirt","format":"qcow2","virtual_size":1}`,
		"box.img":       qcow(capacity),
	}
}

// boxFile writes a box archive with these files and returns its path.
func (h *harness) boxFile(files map[string]string) string {
	h.t.Helper()
	path := filepath.Join(h.t.TempDir(), "test.box")
	f, err := os.Create(path)
	if err != nil {
		h.t.Fatal(err)
	}
	z := gzip.NewWriter(f)
	w := tar.NewWriter(z)
	for name, content := range files {
		err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(content)), Typeflag: tar.TypeReg})
		if err == nil {
			_, err = w.Write([]byte(content))
		}
		if err != nil {
			h.t.Fatal(err)
		}
	}
	for _, c := range []func() error{w.Close, z.Close, f.Close} {
		if err := c(); err != nil {
			h.t.Fatal(err)
		}
	}
	return path
}

// addBox installs "test/box" with these files.
func (h *harness) addBox(files map[string]string) {
	h.t.Helper()
	path := h.boxFile(files)
	if _, err := h.home.Ensure("tmp"); err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.boxes.Add(h.t.Context(), box.AddRequest{
		Sources: []string{path}, Name: "test/box", Providers: []string{Name},
	}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) now() time.Time {
	h.clockMu.Lock()
	defer h.clockMu.Unlock()
	return h.clock
}

func (h *harness) options() Options {
	o := Options{
		Platform: h.platform(), Runner: h.host, Home: h.home, Boxes: h.boxes,
		Connect: h.guest.connect, DetectGuest: h.guest.detect, SecureAccess: h.guest.secure,
		InsecureKeys: func() ([]string, error) { return []string{"insecure"}, nil },
		Folders:      h.folders, Provisioning: h.provisioning,
	}
	o.host = host{
		// Time passes only when the provider waits.
		wait: func(ctx context.Context, d time.Duration) error {
			h.clockMu.Lock()
			h.clock = h.clock.Add(d)
			h.clockMu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Millisecond):
				return nil
			}
		},
		now: h.now,
		uuid: func() string {
			h.uuids++
			return fmt.Sprintf("%08d-0000-4000-8000-000000000000", h.uuids)
		},
		subnets: func() ([]netip.Prefix, error) { return h.subnets, nil },
	}
	return o
}

// machine loads the project again, as a new run of vgo does.
func (h *harness) machine() *core.Machine {
	h.t.Helper()
	p := h.platform()
	loaded, err := load.Load(p, config.PluginTypes{})
	if err != nil {
		h.t.Fatal(err)
	}
	project, err := state.NewProject(p, loaded.Root)
	if err != nil {
		h.t.Fatal(err)
	}
	// Whether libvirt can be used here is tested by itself.
	descriptor := Descriptor(h.options())
	descriptor.Usable = func(context.Context) error { return nil }
	registry := &plugin.Registry{}
	if err := registry.RegisterProvider(descriptor); err != nil {
		h.t.Fatal(err)
	}
	environment, err := core.NewEnvironment(core.Options{
		Project: loaded, Home: h.home, State: project, Registry: registry, UI: h.ui, Platform: p,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	m, err := environment.Machine(h.t.Context(), h.name, Name)
	if err != nil {
		h.t.Fatal(err)
	}
	return m
}

// run runs an action on a freshly loaded machine.
func (h *harness) run(name action.Name, settings ...func(*action.Run)) (*core.Machine, error) {
	h.t.Helper()
	m := h.machine()
	err := m.Action(h.t.Context(), name, func(r *action.Run) {
		for _, set := range settings {
			set(r)
		}
	})
	return m, err
}

func (h *harness) do(name action.Name, settings ...func(*action.Run)) *core.Machine {
	h.t.Helper()
	m, err := h.run(name, settings...)
	if err != nil {
		h.t.Fatalf("%s: %v\n%s", name, err, h.ui.Text())
	}
	return m
}

func snapshot(req core.SnapshotRequest) func(*action.Run) {
	return func(r *action.Run) { core.SnapshotKey.Set(r, req) }
}

// SPDX-License-Identifier: MIT

package virtualbox

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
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
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

const testOVF = `<?xml version="1.0"?>
<Envelope xmlns="http://schemas.dmtf.org/ovf/envelope/1" xmlns:ovf="http://schemas.dmtf.org/ovf/envelope/1">
  <References><File ovf:id="file1" ovf:href="disk.vmdk"/></References>
  <DiskSection><Disk ovf:capacity="10" ovf:capacityAllocationUnits="byte * 2^30" ovf:fileRef="file1"/></DiskSection>
</Envelope>
`

// guest stands for the operating system inside the machine and the SSH
// connection to it.
type guest struct {
	h *harness

	mu       sync.Mutex
	unready  bool  // never answers
	noHalt   bool  // ignores the request to shut down
	haltErr  error // the request fails
	detected []string
	secured  int
	halted   int
	logins   []core.SSHInfo
	networks []core.GuestNetwork // what the guest was told to set up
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

func (g *guest) detect(_ context.Context, _ core.Communicator, configured string) (core.Guest, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.detected = append(g.detected, configured)
	if g.h.plain {
		return system{g}, nil
	}
	return capable{system{g}}, nil
}

func (g *guest) secure(context.Context, core.MachineContext, core.Communicator, core.Guest) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.secured++
	return nil
}

type system struct{ g *guest }

func (s system) Name() string { return "linux" }

func (s system) Halt(context.Context, core.Communicator) error {
	s.g.mu.Lock()
	defer s.g.mu.Unlock()
	s.g.halted++
	if s.g.haltErr != nil || s.g.noHalt {
		return s.g.haltErr
	}
	// The machines of others are called "other ...".
	for _, vm := range s.g.h.vbox.machines() {
		if !strings.HasPrefix(vm.name, "other") {
			s.g.h.vbox.setState(vm.id, "poweroff")
		}
	}
	return nil
}

func (s system) InsertPublicKey(context.Context, core.Communicator, string) error {
	return errors.New("not used")
}

func (s system) RemovePublicKey(context.Context, core.Communicator, string) error {
	return errors.New("not used")
}

// harness is a project on disk with vgo's directories, a box, and the fakes.
type harness struct {
	t       *testing.T
	project string
	home    *state.Home
	boxes   *box.Store
	vbox    *fakeVBox
	guest   *guest
	ui      *uitest.Recorder
	env     map[string]string
	free    uint64
	// hostMB is the free memory of the host, which has four processors.
	hostMB uint64

	clockMu sync.Mutex
	clock   time.Time

	listening map[int]bool // host ports something else listens on
	interrupt chan struct{}

	os      string // the operating system of the host
	netConf string // /etc/vbox/networks.conf; "" means there is none

	folders      *fakeFolders
	provisioning *fakeProvisioning
	// plain makes the guest one that can neither be named nor get networks.
	plain bool
	// tune changes what the provider is made with.
	tune func(*Options)
}

// tempDir is t.TempDir with a removal that waits for Windows to let go of
// files that were just written.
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
	dir := tempDir(t)
	h := &harness{
		t: t, project: filepath.Join(dir, "my project"), ui: &uitest.Recorder{}, free: 1 << 40, hostMB: 1 << 20,
		clock: time.Unix(1_700_000_000, 0), listening: map[int]bool{}, interrupt: make(chan struct{}),
		env: map[string]string{"VGO_HOME": filepath.Join(dir, "home")},
	}
	h.guest = &guest{h: h}
	h.os = "linux"
	h.folders = &fakeFolders{h: h}
	h.provisioning = &fakeProvisioning{h: h}
	h.vbox = newFakeVBox(filepath.Join(dir, "machines", "not yet there"))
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
	path := filepath.Join(h.project, "Vagrantfile")
	if err := os.WriteFile(path, []byte(vagrantfile), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) platform() platform.Platform {
	return platform.Platform{
		OS: h.os, Arch: "amd64",
		LookupEnv:   func(k string) (string, bool) { v, ok := h.env[k]; return v, ok },
		UserHomeDir: func() (string, error) { return filepath.Join(h.project, ".."), nil },
		Getwd:       func() (string, error) { return h.project, nil },
		DiskFree:    func(string) (uint64, error) { return h.free, nil },
		IsAdmin:     func() (bool, error) { return false, nil },
		CPUs:        func() int { return 4 },
		Memory:      func() (uint64, uint64, error) { return h.hostMB << 20, 1 << 40, nil },
	}
}

// boxFile writes a box archive with the Vagrantfile, if any, and returns its
// path.
func (h *harness) boxFile(vagrantfile, ovf string) string {
	h.t.Helper()
	path := filepath.Join(h.t.TempDir(), "test.box")
	f, err := os.Create(path)
	if err != nil {
		h.t.Fatal(err)
	}
	z := gzip.NewWriter(f)
	w := tar.NewWriter(z)
	files := map[string]string{"metadata.json": `{"provider":"virtualbox"}`, "disk.vmdk": "disk"}
	if ovf != "" {
		files["box.ovf"] = ovf
	}
	if vagrantfile != "" {
		files["Vagrantfile"] = vagrantfile
	}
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

// addBox installs the box "test/box".
func (h *harness) addBox() {
	h.t.Helper()
	if _, err := h.home.Ensure("tmp"); err != nil {
		h.t.Fatal(err)
	}
	_, err := h.boxes.Add(h.t.Context(), box.AddRequest{
		Sources: []string{h.boxFile("", testOVF)}, Name: "test/box", Providers: []string{Name},
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) now() time.Time {
	h.clockMu.Lock()
	defer h.clockMu.Unlock()
	return h.clock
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
	options := Options{
		Platform: p, Runner: h.vbox, Home: h.home, Boxes: h.boxes,
		Connect: h.guest.connect, DetectGuest: h.guest.detect, SecureAccess: h.guest.secure,
		InsecureKeys: func() ([]string, error) { return []string{"insecure"}, nil },
		Folders:      h.folders, Provisioning: h.provisioning,
	}
	if h.tune != nil {
		h.tune(&options)
	}
	n := 0
	options.host = host{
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
		now:       h.now,
		random:    func() int { n++; return n },
		portInUse: func(_ context.Context, _ string, port int) bool { return h.listening[port] },
		readFile: func(path string) ([]byte, error) {
			if path != netConfFile {
				return []byte("nameserver 10.0.0.1\n"), nil
			}
			if h.netConf == "" {
				return nil, fs.ErrNotExist
			}
			return []byte(h.netConf), nil
		},
	}
	registry := &plugin.Registry{}
	if err := registry.RegisterProvider(Descriptor(options)); err != nil {
		h.t.Fatal(err)
	}
	environment, err := core.NewEnvironment(core.Options{
		Project: loaded, Home: h.home, State: project, Registry: registry, UI: h.ui,
		Platform: p, Interrupt: h.interrupt,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	m, err := environment.Machine(h.t.Context(), "default", "")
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

func flag(key action.Key[bool]) func(*action.Run) {
	return func(r *action.Run) { key.Set(r, true) }
}

// up brings the machine up and fails the test if that does not work.
func (h *harness) up() *core.Machine {
	h.t.Helper()
	m, err := h.run("up")
	if err != nil {
		h.t.Fatalf("up: %v\n%s", err, h.ui.Text())
	}
	return m
}

// only returns the single machine VirtualBox has.
func (h *harness) only() fakeVM {
	h.t.Helper()
	all := h.vbox.machines()
	if len(all) != 1 {
		h.t.Fatalf("VirtualBox has %s machines, want 1", strconv.Itoa(len(all)))
	}
	return all[0]
}

// capable is a guest that can be named and can set up networks.
type capable struct{ system }

func (c capable) SetHostname(_ context.Context, _ core.Communicator, name string) error {
	c.g.h.vbox.note("guest hostname " + name)
	return nil
}

func (c capable) ConfigureNetworks(_ context.Context, _ core.Communicator, networks []core.GuestNetwork) error {
	c.g.mu.Lock()
	c.g.networks = networks
	c.g.mu.Unlock()
	c.g.h.vbox.note("guest networks")
	return nil
}

// fakeFolders stands for the synced folders.
type fakeFolders struct {
	h        *harness
	checkErr error
	shares   []core.Share // what Prepare asks the provider to share
	enabled  []core.FolderTarget
	cleanErr error
}

func (f *fakeFolders) Cleanup(context.Context, core.MachineContext) error {
	f.h.vbox.note("folders cleanup")
	return f.cleanErr
}

func (f *fakeFolders) Check(core.MachineContext) error {
	f.h.vbox.note("folders check")
	return f.checkErr
}

func (f *fakeFolders) Prepare(ctx context.Context, _ core.MachineContext, host core.SharedFolderHost) error {
	f.h.vbox.note("folders prepare")
	return host.SetShares(ctx, f.shares)
}

func (f *fakeFolders) Enable(_ context.Context, t core.FolderTarget) error {
	f.h.vbox.note("folders enable")
	f.enabled = append(f.enabled, t)
	return nil
}

// fakeProvisioning stands for the provisioners.
type fakeProvisioning struct {
	h                *harness
	checkErr, runErr error
	reboots          bool // a provisioner reboots the machine
	requests         []core.ProvisionRequest
}

func (f *fakeProvisioning) Check(context.Context, core.MachineContext, core.ProvisionRequest) error {
	f.h.vbox.note("provision check")
	return f.checkErr
}

func (f *fakeProvisioning) Run(ctx context.Context, t core.ProvisionTarget, req core.ProvisionRequest) error {
	f.h.vbox.note("provision run")
	f.requests = append(f.requests, req)
	if t.Communicator == nil || t.Machine == nil {
		return errors.New("no target")
	}
	if f.reboots {
		if err := t.AfterReboot(ctx); err != nil {
			return err
		}
	}
	return f.runErr
}

// SPDX-License-Identifier: MIT

package hyperv

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/internal/process"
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

var (
	defaultSwitch = vmSwitch{ID: defaultSwitchID, Name: "Default Switch", Type: "Internal"}
	otherSwitch   = vmSwitch{ID: "11111111-2222-3333-4444-555555555555", Name: "outside", Type: "External"}
)

type fakeVM struct {
	id, name, state string
	dataDir         string
	switchID        string
	addresses       []string
	snapshots       []string
	configured      []configureInput
}

// call is one script the provider ran, with the values it gave.
type call struct {
	script string
	in     map[string]any
	args   []string
}

// fakeHost stands for PowerShell and Hyper-V. It runs nothing that is not one of
// the embedded scripts, word for word.
type fakeHost struct {
	mu       sync.Mutex
	vms      []*fakeVM
	made     int
	switches []vmSwitch
	calls    []call
	notes    []string

	// fail makes a script, or "script action", throw this.
	fail map[string]string
	// halfImport makes the import leave a machine behind and then fail.
	halfImport bool
	diskBytes  uint64 // what the disks of the box can grow to
	noAddress  bool
	noAccess   bool
	noShell    bool
	check      map[string]any
	removed    []string // what the import says it took out
}

func (f *fakeHost) note(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notes = append(f.notes, text)
}

func (f *fakeHost) LookPath(name string) (string, error) {
	if f.noShell || name != powershellName {
		return "", errors.New("not found")
	}
	return `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, nil
}

// scriptOf returns which embedded script a command runs.
func scriptOf(args []string) (string, error) {
	fixed := []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-OutputFormat", "Text", "-EncodedCommand"}
	if len(args) != len(fixed)+1 || !slices.Equal(args[:len(fixed)], fixed) {
		return "", fmt.Errorf("unexpected arguments %q", args)
	}
	raw, err := base64.StdEncoding.DecodeString(args[len(fixed)])
	if err != nil {
		return "", err
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[2*i:])
	}
	text := string(utf16.Decode(units))
	for _, name := range allScripts {
		want, err := script(name)
		if err != nil {
			return "", err
		}
		if text == want {
			return name, nil
		}
	}
	return "", errors.New("the command is not an embedded script")
}

var allScripts = []string{
	scriptCheck, scriptAccess, scriptSwitches, scriptDisks, scriptImport, scriptFind,
	scriptConfigure, scriptStatus, scriptPower, scriptSnapshot,
}

func (f *fakeHost) Run(ctx context.Context, c process.Command) (process.Result, error) {
	if err := ctx.Err(); err != nil {
		return process.Result{}, err
	}
	name, err := scriptOf(c.Args)
	if err != nil {
		return process.Result{}, err
	}
	data, err := io.ReadAll(c.Stdin)
	if err != nil {
		return process.Result{}, err
	}
	for _, b := range data {
		if b >= 0x80 {
			return process.Result{}, fmt.Errorf("the input is not ASCII: %s", data)
		}
	}
	in := map[string]any{}
	if err := json.Unmarshal(data, &in); err != nil {
		return process.Result{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{script: name, in: in, args: c.Args})
	action, _ := in["action"].(string)
	for _, key := range []string{name, name + " " + action} {
		if message, ok := f.fail[key]; ok {
			return answer(errorTag, map[string]any{"message": message}, 1)
		}
	}
	out, err := f.do(name, data)
	if err != nil {
		return answer(errorTag, map[string]any{"message": err.Error()}, 1)
	}
	return answer(resultTag, out, 0)
}

func answer(tag string, v any, exit int) (process.Result, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return process.Result{}, err
	}
	return process.Result{ExitCode: exit, Stdout: []byte("noise\r\n" + tag + string(data) + "\r\n")}, nil
}

func (f *fakeHost) vm(id string) (*fakeVM, error) {
	for _, vm := range f.vms {
		if vm.id == id {
			return vm, nil
		}
	}
	return nil, fmt.Errorf("there is no machine %s", id)
}

func (f *fakeHost) newVM(dataDir string) *fakeVM {
	f.made++
	vm := &fakeVM{
		id: fmt.Sprintf("00000000-0000-0000-0000-%012d", f.made), name: "from the box", state: "Off",
		dataDir: dataDir, addresses: []string{"fe80::1", "169.254.3.4", "172.20.0.7"},
	}
	f.vms = append(f.vms, vm)
	return vm
}

func (f *fakeHost) do(name string, data []byte) (any, error) {
	decode := func(v any) error { return json.Unmarshal(data, v) }
	switch name {
	case scriptCheck:
		return f.check, nil
	case scriptAccess:
		return map[string]any{"access": !f.noAccess}, nil
	case scriptDisks:
		return map[string]any{"bytes": f.diskBytes}, nil
	case scriptSwitches:
		return map[string]any{"switches": f.switches}, nil
	case scriptImport:
		var in importInput
		if err := decode(&in); err != nil {
			return nil, err
		}
		if _, err := os.Stat(in.Config); err != nil {
			return nil, err
		}
		dir := filepath.Join(in.DataDir, boxDisksDir)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, err
		}
		for _, disk := range in.Disks {
			content, err := os.ReadFile(filepath.Join(in.BoxDisks, disk))
			if err != nil {
				return nil, err
			}
			if err := os.WriteFile(filepath.Join(dir, disk), content, 0o600); err != nil {
				return nil, err
			}
		}
		vm := f.newVM(in.DataDir)
		if f.halfImport {
			vm.state = "Saved"
			return nil, errors.New("the import broke off")
		}
		return map[string]any{"id": vm.id, "removed": f.removed}, nil
	case scriptFind:
		var in struct {
			DataDir string `json:"dataDir"`
		}
		if err := decode(&in); err != nil {
			return nil, err
		}
		ids := []string{}
		for _, vm := range f.vms {
			if vm.dataDir == in.DataDir {
				ids = append(ids, vm.id)
			}
		}
		return map[string]any{"ids": ids}, nil
	case scriptConfigure:
		var in configureInput
		if err := decode(&in); err != nil {
			return nil, err
		}
		vm, err := f.vm(in.VM)
		if err != nil {
			return nil, err
		}
		if vm.state != "Off" {
			return nil, errors.New("the machine is not off")
		}
		if in.Name != "" {
			vm.name = in.Name
		}
		if in.Switch != "" {
			vm.switchID = in.Switch
		}
		vm.configured = append(vm.configured, in)
		f.notes = append(f.notes, "configure")
		return map[string]any{}, nil
	case scriptStatus:
		var in statusInput
		if err := decode(&in); err != nil {
			return nil, err
		}
		vm, err := f.vm(in.VM)
		if err != nil {
			return map[string]any{"state": "not_created", "addresses": []string{}}, nil
		}
		addresses := []string{}
		if in.Addresses && vm.state == "Running" && !f.noAddress {
			addresses = vm.addresses
		}
		return map[string]any{"state": vm.state, "addresses": addresses}, nil
	case scriptPower:
		var in powerInput
		if err := decode(&in); err != nil {
			return nil, err
		}
		return f.power(in)
	case scriptSnapshot:
		var in snapshotInput
		if err := decode(&in); err != nil {
			return nil, err
		}
		return f.snapshot(in)
	}
	return nil, fmt.Errorf("unknown script %q", name)
}

func (f *fakeHost) power(in powerInput) (any, error) {
	vm, err := f.vm(in.VM)
	if err != nil {
		return nil, err
	}
	from := map[string][]string{
		powerStart: {"Off", "Saved"}, powerTurnOff: {"Running", "Paused", "Starting"}, powerResume: {"Paused"},
		powerSave: {"Running", "Paused"}, powerDiscard: {"Saved"}, powerDelete: {"Off", "Saved"},
	}[in.Action]
	if !slices.Contains(from, vm.state) {
		return nil, fmt.Errorf("cannot %s a machine that is %s", in.Action, vm.state)
	}
	f.notes = append(f.notes, in.Action)
	switch in.Action {
	case powerStart, powerResume:
		vm.state = "Running"
	case powerTurnOff, powerDiscard:
		vm.state = "Off"
	case powerSave:
		vm.state = "Saved"
	case powerDelete:
		f.vms = slices.DeleteFunc(f.vms, func(other *fakeVM) bool { return other == vm })
	}
	return map[string]any{}, nil
}

func (f *fakeHost) snapshot(in snapshotInput) (any, error) {
	vm, err := f.vm(in.VM)
	if err != nil {
		return nil, err
	}
	i := slices.Index(vm.snapshots, in.Name)
	switch in.Action {
	case snapshotList:
	case snapshotSave:
		vm.snapshots = append(vm.snapshots, in.Name)
	case snapshotRestore:
		if i < 0 {
			return nil, errors.New("no checkpoint")
		}
		vm.state = "Off"
	case snapshotDelete:
		if i < 0 {
			return nil, errors.New("no checkpoint")
		}
		vm.snapshots = slices.Delete(vm.snapshots, i, i+1)
	}
	if in.Action != snapshotList {
		f.notes = append(f.notes, "snapshot "+in.Action)
	}
	return map[string]any{"names": vm.snapshots}, nil
}

// ran returns the calls of one script.
func (f *fakeHost) ran(script string) []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []call
	for _, c := range f.calls {
		if c.script == script {
			out = append(out, c)
		}
	}
	return out
}

// took returns what was noted and starts over.
func (f *fakeHost) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.notes
	f.notes = nil
	return out
}

// guest stands for the system inside the machine and the SSH connection to it.
type guest struct {
	h *harness

	mu      sync.Mutex
	unready bool
	logins  []core.SSHInfo
	info    func(context.Context) (*core.SSHInfo, error)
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
	for _, vm := range l.g.h.host.vms {
		vm.state = "Off"
	}
	return nil
}

func (l linux) InsertPublicKey(context.Context, core.Communicator, string) error { return nil }
func (l linux) RemovePublicKey(context.Context, core.Communicator, string) error { return nil }

func (l linux) SetHostname(_ context.Context, _ core.Communicator, name string) error {
	l.g.h.host.note("guest hostname " + name)
	return nil
}

type folders struct {
	h *harness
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
		return errors.New("hyper-v has no shared folders to give")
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
	home    *state.Home
	boxes   *box.Store
	host    *fakeHost
	guest   *guest
	ui      *uitest.Recorder
	env     map[string]string
	free    uint64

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
		t: t, project: filepath.Join(dir, project), ui: &uitest.Recorder{}, free: 1 << 40,
		clock: time.Unix(1_700_000_000, 0),
		env:   map[string]string{"VGO_HOME": filepath.Join(dir, "home")},
		host:  &fakeHost{diskBytes: 1 << 30, switches: []vmSwitch{otherSwitch, defaultSwitch}, fail: map[string]string{}},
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
		OS: "windows", Arch: "amd64",
		LookupEnv:   func(k string) (string, bool) { v, ok := h.env[k]; return v, ok },
		UserHomeDir: func() (string, error) { return filepath.Join(h.project, ".."), nil },
		Getwd:       func() (string, error) { return h.project, nil },
		DiskFree:    func(string) (uint64, error) { return h.free, nil },
		IsAdmin:     func() (bool, error) { return false, nil },
		CPUs:        func() int { return 4 },
		Memory:      func() (uint64, uint64, error) { return 4096 << 20, 8192 << 20, nil },
	}
}

// boxFiles is what a box made by Export-VM holds.
func defaultBox() map[string]string {
	return map[string]string{
		"metadata.json":                  `{"provider":"hyperv"}`,
		"Virtual Machines/ABCD.vmcx":     "machine",
		"Virtual Hard Disks/disk 1.vhdx": "disk",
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
	n := 0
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
		now:    h.now,
		random: func() int { n++; return n },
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
	// Whether Hyper-V can be used here is tested by itself.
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

func (h *harness) do(name action.Name, settings ...func(*action.Run)) *core.Machine {
	h.t.Helper()
	m, err := h.run(name, settings...)
	if err != nil {
		h.t.Fatalf("%s: %v\n%s", name, err, h.ui.Text())
	}
	return m
}

func (h *harness) only() *fakeVM {
	h.t.Helper()
	h.host.mu.Lock()
	defer h.host.mu.Unlock()
	if len(h.host.vms) != 1 {
		h.t.Fatalf("Hyper-V has %d machines, want 1", len(h.host.vms))
	}
	return h.host.vms[0]
}

func (h *harness) none() {
	h.t.Helper()
	h.host.mu.Lock()
	defer h.host.mu.Unlock()
	if len(h.host.vms) != 0 {
		h.t.Fatalf("Hyper-V still has %d machines: %+v", len(h.host.vms), h.host.vms[0])
	}
}

func snapshot(req core.SnapshotRequest) func(*action.Run) {
	return func(r *action.Run) { core.SnapshotKey.Set(r, req) }
}

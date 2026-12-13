package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

// program stands for the docker program: it makes in the fake engine what
// "docker create" and "docker build" would.
type program struct {
	h       *harness
	missing bool
	fails   string // what it writes before it gives up

	mu    sync.Mutex
	calls []process.Command
}

func (p *program) LookPath(name string) (string, error) {
	if p.missing {
		return "", errors.New("not found")
	}
	return name, nil
}

func (p *program) Run(_ context.Context, c process.Command) (process.Result, error) {
	p.mu.Lock()
	p.calls = append(p.calls, c)
	p.mu.Unlock()
	if p.fails != "" {
		return process.Result{ExitCode: 125, Stderr: []byte(p.fails)}, nil
	}
	e := p.h.engine
	e.mu.Lock()
	defer e.mu.Unlock()
	labels := map[string]string{}
	for i, a := range c.Args {
		if a == "--label" {
			k, v, _ := strings.Cut(c.Args[i+1], "=")
			labels[k] = v
		}
	}
	switch c.Args[0] {
	case "create":
		image := ""
		for _, a := range c.Args {
			if e.image(a) != nil {
				image = a
			}
		}
		name := c.Args[slices.Index(c.Args, "--name")+1]
		made := e.add(name, container.Config{Image: image, Labels: labels}, container.HostConfig{})
		return process.Result{Stdout: []byte(made.id + "\n")}, nil
	case "build":
		id := e.addImage(labels)
		file := c.Args[slices.Index(c.Args, "--iidfile")+1]
		if err := os.WriteFile(file, []byte(id), 0o600); err != nil {
			return process.Result{}, err
		}
		return process.Result{}, nil
	}
	return process.Result{}, errors.New("unexpected command")
}

func (p *program) lines() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, c := range p.calls {
		out = append(out, strings.Join(c.Args, " "))
	}
	return out
}

// guest stands for the system in the container and the way to it.
type guest struct {
	mu      sync.Mutex
	unready bool
	logins  []core.SSHInfo
	secured int
	closed  int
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
func (c communicator) Close() error {
	c.g.mu.Lock()
	defer c.g.mu.Unlock()
	c.g.closed++
	return nil
}

type linux struct{}

func (linux) Name() string                                  { return "linux" }
func (linux) Halt(context.Context, core.Communicator) error { return nil }
func (linux) InsertPublicKey(context.Context, core.Communicator, string) error {
	return errors.New("not used")
}
func (linux) RemovePublicKey(context.Context, core.Communicator, string) error {
	return errors.New("not used")
}

type provisioning struct {
	checkErr, runErr error
	runs             []core.ProvisionRequest
}

func (p *provisioning) Check(context.Context, core.MachineContext, core.ProvisionRequest) error {
	return p.checkErr
}

func (p *provisioning) Run(_ context.Context, t core.ProvisionTarget, req core.ProvisionRequest) error {
	if t.Communicator == nil || t.Guest == nil {
		return errors.New("no target")
	}
	p.runs = append(p.runs, req)
	return p.runErr
}

// progress records each task: its label, how many steps it announced and how
// many it counted.
type progress struct {
	mu    sync.Mutex
	tasks []string
}

func (p *progress) Start(label string, total int64, _ ui.Unit) ui.Task {
	return &task{Task: ui.Discard.Start("", 0, ui.Steps), p: p, label: label, total: total}
}

type task struct {
	ui.Task
	p           *progress
	label       string
	done, total int64
}

func (t *task) Add(n int64) { t.done += n }

func (t *task) Finish(err error) {
	t.p.mu.Lock()
	defer t.p.mu.Unlock()
	line := fmt.Sprintf("%s %d/%d", t.label, t.done, t.total)
	if err != nil {
		line += " failed"
	}
	t.p.tasks = append(t.p.tasks, line)
}

// take returns the finished tasks and forgets them.
func (p *progress) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.tasks
	p.tasks = nil
	return out
}

type harness struct {
	t       *testing.T
	project string
	home    *state.Home
	engine  *engine
	program *program
	guest   *guest
	prov    *provisioning
	ui      *uitest.Recorder
	env     map[string]string

	progress progress

	clockMu   sync.Mutex
	clock     time.Time
	listening map[int]bool // host ports something else listens on
	interrupt chan struct{}
	name      string // the machine the tests work on
}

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

// vagrantfile wraps settings of a Vagrantfile.
func vagrantfile(lines ...string) string {
	return "Vagrant.configure(\"2\") do |config|\n" + strings.Join(lines, "\n") + "\nend\n"
}

// provided wraps settings of the docker provider.
func provided(lines ...string) string {
	return "config.vm.provider \"docker\" do |d|\n" + strings.Join(lines, "\n") + "\nend"
}

func newHarness(t *testing.T, vagrantfile string) *harness {
	t.Helper()
	dir := tempDir(t)
	h := &harness{
		t: t, project: filepath.Join(dir, "my project"), ui: &uitest.Recorder{},
		clock: time.Unix(1_700_000_000, 0), listening: map[int]bool{}, interrupt: make(chan struct{}),
		env: map[string]string{"VGO_HOME": filepath.Join(dir, "home")},
	}
	h.engine = newEngine(t)
	h.program = &program{h: h}
	h.guest = &guest{}
	h.prov = &provisioning{}
	h.file("Vagrantfile", vagrantfile)
	home, err := state.NewHome(h.platform())
	if err != nil {
		t.Fatal(err)
	}
	h.home = home
	return h
}

// file writes a file of the project.
func (h *harness) file(name, content string) {
	h.t.Helper()
	path := filepath.Join(h.project, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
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
	}
}

func (h *harness) options() Options {
	o := Options{
		Platform: h.platform(), Runner: h.program, Home: h.home,
		Connect:     h.guest.connect,
		DetectGuest: func(context.Context, core.Communicator, string) (core.Guest, error) { return linux{}, nil },
		SecureAccess: func(context.Context, core.MachineContext, core.Communicator, core.Guest) error {
			h.guest.secured++
			return nil
		},
		InsecureKeys: func() ([]string, error) { return []string{"insecure"}, nil },
		Provisioning: h.prov,
		Progress:     &h.progress,
		API: func(context.Context) (client.APIClient, error) {
			return client.New(client.WithHost("tcp://" + h.engine.server.Listener.Addr().String()))
		},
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
		now: func() time.Time {
			h.clockMu.Lock()
			defer h.clockMu.Unlock()
			return h.clock
		},
		portInUse: func(_ context.Context, _ string, port int) bool { return h.listening[port] },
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
	registry := &plugin.Registry{}
	if err := registry.RegisterProvider(Descriptor(h.options())); err != nil {
		h.t.Fatal(err)
	}
	environment, err := core.NewEnvironment(core.Options{
		Project: loaded, Home: h.home, State: project, Registry: registry, UI: h.ui,
		Platform: p, Interrupt: h.interrupt,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	name := h.name
	if name == "" {
		name = "default"
	}
	m, err := environment.Machine(h.t.Context(), name, Name)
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

// must runs an action and fails the test if it does not work.
func (h *harness) must(name action.Name, settings ...func(*action.Run)) *core.Machine {
	h.t.Helper()
	m, err := h.run(name, settings...)
	if err != nil {
		h.t.Fatalf("%s: %v\n%s", name, err, h.ui.Text())
	}
	return m
}

func (h *harness) state() string {
	h.t.Helper()
	s, err := h.machine().State(h.t.Context())
	if err != nil {
		h.t.Fatalf("state: %v", err)
	}
	return string(s.ID)
}

// said reports whether the user was told something with the text.
func (h *harness) said(text string) bool { return strings.Contains(h.ui.Text(), text) }

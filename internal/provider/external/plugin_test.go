package external

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/pluginhost"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// The tests run this test program as the plugin, so that a crash is one and a
// call that hangs has to be ended. What its provider made is in a directory that
// the test reads too. A copy of the program in that directory is the plugin.
const pluginName = "vgo-test-plugin.exe"

func TestMain(m *testing.M) {
	if path, err := os.Executable(); err == nil && filepath.Base(path) == pluginName {
		sdk.Serve(testPlugin(world{filepath.Dir(path)}))
		return
	}
	os.Exit(m.Run())
}

func newWorld(t *testing.T) world {
	t.Helper()
	w := world{tempDir(t)}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Link(self, w.program()); err == nil {
		return w
	}
	data, err := os.ReadFile(self)
	if err == nil {
		err = os.WriteFile(w.program(), data, 0o700) // #nosec G306 -- a program
	}
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func (w world) program() string { return filepath.Join(w.dir, pluginName) }

// world is the directory with what the machines of the plugin are doing.
type world struct{ dir string }

type fakeMachine struct {
	State     sdk.MachineState
	Snapshots []string
	Ports     []sdk.ForwardedPort
	Settings  sdk.Values
	Box       *sdk.Box
}

func (w world) path(id string) string { return filepath.Join(w.dir, "machine-"+id) }

func (w world) read(id string) (fakeMachine, error) {
	var m fakeMachine
	data, err := os.ReadFile(w.path(id))
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(data, &m)
}

func (w world) save(id string, m fakeMachine) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return os.WriteFile(w.path(id), data, 0o600)
}

func (w world) change(id string, change func(*fakeMachine)) error {
	m, err := w.read(id)
	if err != nil {
		return err
	}
	change(&m)
	return w.save(id, m)
}

// machines returns the IDs of the machines that are there.
func (w world) machines(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(w.path("*"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range files {
		files[i] = strings.TrimPrefix(filepath.Base(files[i]), "machine-")
	}
	return files
}

func (w world) note(line string) error {
	f, err := os.OpenFile(filepath.Join(w.dir, "journal"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(line + "\n")
	return errors.Join(err, f.Close())
}

// journal returns the calls the plugin got, without the questions about state.
func (w world) journal(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(w.dir, "journal"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var out []string
	for line := range strings.Lines(string(data)) {
		if line = strings.TrimSpace(line); line != "state" && line != "ssh" {
			out = append(out, line)
		}
	}
	return out
}

// fault makes the calls of a name go wrong: "crash" before the work, "late" to
// crash after it, "fail", "hang" deaf to everything, "wait" until cancelled, or
// "chatty", which works long and says so.
func (w world) fault(t *testing.T, call, kind string) {
	t.Helper()
	path := filepath.Join(w.dir, "fault-"+call)
	var err error
	if kind == "" {
		err = os.Remove(path)
	} else {
		err = os.WriteFile(path, []byte(kind), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// do carries out a call with the fault it is to have.
func (w world) do(ctx context.Context, call string, m sdk.ProviderMachine, work func() error) error {
	if err := w.note(call); err != nil {
		return err
	}
	kind, _ := os.ReadFile(filepath.Join(w.dir, "fault-"+call))
	switch string(kind) {
	case "crash":
		os.Exit(3)
	case "fail":
		return errors.New("the " + call + " went wrong")
	case "hang":
		if err := w.note("hanging"); err != nil {
			return err
		}
		time.Sleep(time.Hour)
	case "wait":
		if err := w.note("waiting"); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	case "chatty":
		for range 8 {
			time.Sleep(500 * time.Millisecond)
			m.Output("still at it")
		}
	}
	err := work()
	if string(kind) == "late" {
		os.Exit(3)
	}
	return err
}

func testPlugin(w world) sdk.Plugin {
	return sdk.Plugin{Name: "tester", Version: "1", Providers: []sdk.ProviderFactory{
		{Type: "full", New: func() sdk.Provider { return full{basic{w}} }},
		{Type: "boxed", New: func() sdk.Provider { return basic{w} }, BoxFormats: []string{"virtualbox", "boxed"}},
	}}
}

type basic struct{ w world }

func (b basic) Usable(ctx context.Context) error {
	return b.w.do(ctx, "usable", nil, func() error { return nil })
}

func (b basic) Check(ctx context.Context, m sdk.ProviderMachine) error {
	return b.w.do(ctx, "check", m, func() error {
		for name := range m.Settings() {
			if name != "size" && name != "tags" {
				return fmt.Errorf("unknown setting %q", name)
			}
		}
		return nil
	})
}

func (b basic) State(ctx context.Context, m sdk.ProviderMachine) (state sdk.MachineState, err error) {
	err = b.w.do(ctx, "state", m, func() error {
		got, err := b.w.read(m.ID())
		if errors.Is(err, os.ErrNotExist) {
			state = sdk.NotCreated
			return nil
		}
		state = got.State
		return err
	})
	return state, err
}

func (b basic) Create(ctx context.Context, m sdk.ProviderMachine) error {
	return b.w.do(ctx, "create", m, func() error {
		id, _ := os.ReadFile(filepath.Join(b.w.dir, "next-id"))
		if len(id) == 0 {
			id = []byte("m1")
		}
		if string(id) != "none" {
			if err := m.Created(ctx, string(id)); err != nil {
				return err
			}
		}
		if err := os.WriteFile(filepath.Join(m.DataDir(), "plugin-file"), nil, 0o600); err != nil {
			return err
		}
		if err := b.w.save(string(id), fakeMachine{State: sdk.Stopped, Settings: m.Settings(), Box: m.Box()}); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(b.w.dir, "create-half")); err == nil {
			return errors.New("the disk is full")
		}
		return nil
	})
}

func (b basic) to(ctx context.Context, call string, m sdk.ProviderMachine, state sdk.MachineState) error {
	return b.w.do(ctx, call, m, func() error {
		return b.w.change(m.ID(), func(f *fakeMachine) { f.State, f.Ports = state, m.Ports() })
	})
}

func (b basic) Start(ctx context.Context, m sdk.ProviderMachine) error {
	return b.to(ctx, "start", m, sdk.Running)
}

func (b basic) Halt(ctx context.Context, m sdk.ProviderMachine, force bool) error {
	if force {
		return b.to(ctx, "force-halt", m, sdk.Stopped)
	}
	return b.to(ctx, "halt", m, sdk.Stopped)
}

func (b basic) Destroy(ctx context.Context, m sdk.ProviderMachine) error {
	return b.w.do(ctx, "destroy", m, func() error {
		if err := os.Remove(b.w.path(m.ID())); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
}

func (b basic) SSHInfo(ctx context.Context, m sdk.ProviderMachine) (info *sdk.SSHInfo, err error) {
	err = b.w.do(ctx, "ssh", m, func() error {
		data, err := os.ReadFile(filepath.Join(b.w.dir, "ssh-info"))
		if errors.Is(err, os.ErrNotExist) {
			info = &sdk.SSHInfo{Host: "127.0.0.1", Port: 2222}
			return nil
		}
		if err != nil {
			return err
		}
		return json.Unmarshal(data, &info)
	})
	return info, err
}

// full has every optional part.
type full struct{ basic }

func (f full) Suspend(ctx context.Context, m sdk.ProviderMachine) error {
	return f.to(ctx, "suspend", m, sdk.Suspended)
}

func (f full) Resume(ctx context.Context, m sdk.ProviderMachine) error {
	return f.to(ctx, "resume", m, sdk.Running)
}

func (f full) ForwardedPorts(ctx context.Context, m sdk.ProviderMachine) (ports []sdk.ForwardedPort, err error) {
	err = f.w.do(ctx, "ports", m, func() error {
		got, err := f.w.read(m.ID())
		ports = got.Ports
		return err
	})
	return ports, err
}

func (f full) Snapshots(ctx context.Context, m sdk.ProviderMachine) (names []string, err error) {
	err = f.w.do(ctx, "snapshots", m, func() error {
		got, err := f.w.read(m.ID())
		names = got.Snapshots
		return err
	})
	return names, err
}

func (f full) SaveSnapshot(ctx context.Context, m sdk.ProviderMachine, name string) error {
	return f.w.do(ctx, "save", m, func() error {
		return f.w.change(m.ID(), func(x *fakeMachine) { x.Snapshots = append(x.Snapshots, name) })
	})
}

func (f full) RestoreSnapshot(ctx context.Context, m sdk.ProviderMachine, _ string) error {
	return f.w.do(ctx, "restore", m, func() error {
		got, err := f.w.read(m.ID())
		if err == nil && got.State != sdk.Stopped {
			err = errors.New("the machine is not off")
		}
		return err
	})
}

func (f full) DeleteSnapshot(ctx context.Context, m sdk.ProviderMachine, name string) error {
	return f.w.do(ctx, "unsave", m, func() error {
		return f.w.change(m.ID(), func(x *fakeMachine) {
			x.Snapshots = slices.DeleteFunc(x.Snapshots, func(s string) bool { return s == name })
		})
	})
}

// startPlugin runs this program as the plugin.
func startPlugin(w world) func(context.Context, string, func(string)) (Plugin, func() error, error) {
	return func(ctx context.Context, kind string, log func(string)) (Plugin, func() error, error) {
		c, err := pluginhost.Start(ctx, pluginhost.Options{Path: w.program(), Log: log})
		if err != nil {
			return nil, nil, err
		}
		if err := w.note("started"); err != nil {
			return nil, nil, errors.Join(err, c.Close())
		}
		return c.Provider(kind), c.Close, nil
	}
}

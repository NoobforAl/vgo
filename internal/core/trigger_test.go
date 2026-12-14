package core_test

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/provision"
	"github.com/NoobforAl/vgo/internal/trigger"
	"github.com/NoobforAl/vgo/test/fakes"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

// hooks runs the commands of triggers: each is one word, which says its exit
// status after a dash, if any. It notes what the provider had done by then.
type hooks struct {
	world *fakes.World
	mu    sync.Mutex
	ran   []string
	seen  map[string]string // the log of the machine when a command ran
}

func (h *hooks) LookPath(name string) (string, error) { return name, nil }

func (h *hooks) Run(_ context.Context, c process.Command) (process.Result, error) {
	// PowerShell is given the text last; elsewhere the word is the program.
	words := append([]string{c.Path}, c.Args...)
	word := words[len(words)-1]
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ran = append(h.ran, word)
	if h.seen == nil {
		h.seen = map[string]string{}
	}
	h.seen[word] = strings.Join(h.world.Log("default"), ", ")
	if strings.HasSuffix(word, "-fails") {
		return process.Result{ExitCode: 1}, nil
	}
	return process.Result{}, nil
}

func triggerFixture(t *testing.T, triggers string) (*fixture, *hooks) {
	t.Helper()
	f := newFixture(t, "Vagrant.configure(\"2\") do |c|\n  c.vm.box = \"b\"\n"+triggers+"end\n")
	h := &hooks{world: f.world}
	f.runner = h
	return f, h
}

func TestTriggersRunAroundTheAction(t *testing.T) {
	f, h := triggerFixture(t, `
  c.trigger.before :up, run: {inline: "pre"}
  c.trigger.after :up, run: {inline: "post"}
  c.trigger.before :all, run: {inline: "any"}
  c.trigger.after :halt, run: {inline: "stopped"}
`)
	m := f.machine(f.open(), "default")
	f.do(m, "up")

	if want := []string{"pre", "any", "post"}; !slices.Equal(h.ran, want) {
		t.Fatalf("ran %q, want %q", h.ran, want)
	}
	if h.seen["pre"] != "" || h.seen["any"] != "" {
		t.Errorf("before up the provider had done %q", h.seen["pre"])
	}
	if !strings.Contains(h.seen["post"], fakes.StepReady) {
		t.Errorf("after up the provider had done %q", h.seen["post"])
	}
}

func TestTriggerFailureBeforeKeepsTheActionFromRunning(t *testing.T) {
	f, h := triggerFixture(t, `
  c.trigger.before :up, run: {inline: "no-fails"}
  c.trigger.before :up, run: {inline: "never"}
  c.trigger.after :up, run: {inline: "nor-this"}
`)
	m := f.machine(f.open(), "default")
	err := m.Action(t.Context(), "up")
	if !errors.Is(err, trigger.ErrBadExit) {
		t.Fatalf("error = %v, want a bad exit status", err)
	}
	if got := f.log(); got != "" {
		t.Errorf("the provider did %q", got)
	}
	if want := []string{"no-fails"}; !slices.Equal(h.ran, want) {
		t.Errorf("ran %q, want %q", h.ran, want)
	}
	f.assertState(m, core.StateNotCreated)
	// The lock of the machine was given back.
	if err := m.Action(t.Context(), "up"); errors.Is(err, apperr.New("machine_action_locked", "")) {
		t.Errorf("the machine is still locked: %v", err)
	}
}

func TestTriggerContinueOnError(t *testing.T) {
	f, h := triggerFixture(t, `
  c.trigger.before :up, on_error: :continue, run: {inline: "no-fails"}
  c.trigger.after :up, run: {inline: "post"}
`)
	m := f.machine(f.open(), "default")
	f.do(m, "up")
	f.assertState(m, fakes.Running)
	if want := []string{"no-fails", "post"}; !slices.Equal(h.ran, want) {
		t.Errorf("ran %q, want %q", h.ran, want)
	}
}

func TestTriggersAfterAnAction(t *testing.T) {
	f, h := triggerFixture(t, `
  c.trigger.after :up, run: {inline: "post-fails"}
`)
	f.world.Inject("default", fakes.StepBoot, fakes.Fault{Err: errBoom})
	m := f.machine(f.open(), "default")
	if err := m.Action(t.Context(), "up"); !errors.Is(err, errBoom) || len(h.ran) != 0 {
		t.Fatalf("a failed up: error %v, ran %q", err, h.ran)
	}

	f.world.Inject("default", fakes.StepBoot, fakes.Fault{})
	if err := m.Action(t.Context(), "up"); !errors.Is(err, trigger.ErrBadExit) {
		t.Fatalf("error = %v, want that of the trigger", err)
	}
	// What the action did is kept.
	f.assertState(m, fakes.Running)
}

func TestTriggerAbort(t *testing.T) {
	f, h := triggerFixture(t, `
  c.trigger.before :up, abort: 3
  c.trigger.after :up, run: {inline: "post"}
`)
	m := f.machine(f.open(), "default")
	err := m.Action(t.Context(), "up")
	if !errors.Is(err, trigger.ErrAbort) || apperr.ExitCode(err) != 3 {
		t.Fatalf("error = %v with status %d, want an abort with 3", err, apperr.ExitCode(err))
	}
	if f.log() != "" || len(h.ran) != 0 {
		t.Errorf("provider %q, ran %q", f.log(), h.ran)
	}
}

// As in Vagrant, the other machines of a parallel run finish, and the status of
// the abort is that of vgo unless one of them failed.
func TestTriggerAbortInAParallelBatch(t *testing.T) {
	world := &fakes.World{}
	d := world.Descriptor("fake")
	d.Parallel = true
	f := newFixture(t, `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.define "a" do |a|
    a.trigger.before :up, abort: 5
  end
  c.vm.define "b"
end
`, d)
	f.world = world
	e := f.open()
	machines, err := e.Targets(t.Context(), nil, core.TargetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	err = e.RunBatch(t.Context(), machines, true, up)
	if !errors.Is(err, trigger.ErrAbort) || apperr.ExitCode(err) != 5 {
		t.Fatalf("error = %v with status %d, want an abort with 5", err, apperr.ExitCode(err))
	}
	if _, batch := errors.AsType[*core.BatchError](err); batch {
		t.Errorf("an abort alone is reported as a batch failure: %v", err)
	}
	if st, err := machines[1].State(t.Context()); err != nil || st.ID != fakes.Running {
		t.Errorf("the other machine: %v, %v", st, err)
	}

	world.Inject("b", fakes.StepProvision, fakes.Fault{Err: errBoom})
	err = e.RunBatch(t.Context(), machines, true, func(ctx context.Context, m *core.Machine) error {
		return m.Action(ctx, map[string]action.Name{"a": "up", "b": "provision"}[m.Name()])
	})
	batch, ok := errors.AsType[*core.BatchError](err)
	if !ok || len(batch.Failures) != 1 || batch.Failures[0].Machine != "b" {
		t.Errorf("error = %v, want the failure of b alone", err)
	}
}

// scripting gives the fake provider the run_remote of triggers, with the real
// shell provisioner and a communicator that records.
type scripting struct {
	core.Provider
	m      core.MachineContext
	access core.ScriptAccess
}

func (s scripting) RunScript(ctx context.Context, script *config.Provisioner) error {
	return s.access.Run(ctx, s.m, script)
}

func TestTriggerRunRemote(t *testing.T) {
	world := &fakes.World{}
	comm := &remote.Communicator{}
	d := world.Descriptor("fake")
	inner := d.New
	var f *fixture
	d.New = func(m core.MachineContext) (core.Provider, error) {
		p, err := inner(m)
		return scripting{Provider: p, m: m, access: core.ScriptAccess{
			Connect: func(core.MachineContext, func(context.Context) (*core.SSHInfo, error)) (core.Communicator, error) {
				return comm, nil
			},
			SSHInfo: p.SSHInfo,
			DetectGuest: func(context.Context, core.Communicator, string) (core.Guest, error) {
				return &remote.Guest{}, nil
			},
			Provisioning: provision.New(provision.Options{Platform: f.platform()}),
		}}, err
	}
	f = newFixture(t, `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.trigger.before :up, run_remote: {inline: "too early"}, on_error: :continue
  c.trigger.before :halt, run_remote: {inline: "save things", env: {A: "1"}}
end
`, d)
	f.world = world
	m := f.machine(f.open(), "default")

	f.do(m, "up")
	if got := comm.Events(); len(got) != 0 {
		t.Fatalf("a machine that does not exist was asked %q", got)
	}
	if !strings.Contains(f.ui.Text("error"), "not_created") {
		t.Errorf("errors: %q", f.ui.Text("error"))
	}

	f.do(m, "halt")
	events := comm.Events()
	uploads := comm.Uploads()
	if len(uploads) != 1 || string(uploads[0].Content) != "save things" {
		t.Fatalf("uploads = %+v", uploads)
	}
	if !slices.ContainsFunc(events, func(e string) bool { return strings.HasPrefix(e, "sudo chmod +x") && strings.Contains(e, "A='1'") }) {
		t.Errorf("events = %q", events)
	}
	if events[len(events)-1] != "close" {
		t.Errorf("the connection was left open: %q", events)
	}
	// The script of a trigger does not count as provisioning the machine.
	if _, err := m.Data().ReadFile("action_provision"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the machine is recorded as provisioned: %v", err)
	}
	f.assertState(m, fakes.PowerOff)
}

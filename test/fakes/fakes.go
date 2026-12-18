// Package fakes is a provider that pretends, for tests. Its machines exist only
// in the memory of a World. The vgo binary must never register it.
package fakes

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/hostcheck"
)

// The states of a fake machine besides core.StateNotCreated.
const (
	Running  core.StateID = "running"
	PowerOff core.StateID = "poweroff"
	Saved    core.StateID = "saved"
)

// The steps at which a Fault can be injected. A step does its work first and
// meets the fault afterwards, so that there is something to roll back. StepState
// is the query of the provider's State, which belongs to no chain.
const (
	StepValidate = "fake.validate" // up
	StepImport   = "fake.import"   // up: creates the machine and sets its ID
	StepBoot     = "fake.boot"     // up: starts it
	StepReady    = "fake.ready"    // up
	StepShutdown = "fake.shutdown" // halt: stops it
	StepHalted   = "fake.halted"   // halt
	StepPowerOff = "fake.poweroff" // destroy
	StepDelete   = "fake.delete"   // destroy: removes it and clears the ID
	StepState    = "fake.state"
	// StepProvision is the step of "provision".
	StepProvision       = "fake.provision"
	StepReloadHalt      = "fake.reload.halt" // reload: stops it
	StepReloadBoot      = "fake.reload.boot" // reload: starts it
	StepSuspend         = "fake.suspend"     // suspend: saves it
	StepResume          = "fake.resume"      // resume: starts a saved one
	StepSnapshotSave    = "fake.snapshot.save"
	StepSnapshotRestore = "fake.snapshot.restore"
	StepSnapshotDelete  = "fake.snapshot.delete"
	StepPackage         = "fake.package" // package: only recorded
)

// Gate holds a step until it is released or the step's context is cancelled.
type Gate struct {
	reached, release     chan struct{}
	arrive, releaseGuard sync.Once
}

// NewGate returns a closed gate.
func NewGate() *Gate {
	return &Gate{reached: make(chan struct{}), release: make(chan struct{})}
}

// Reached is closed when a step arrives at the gate.
func (g *Gate) Reached() <-chan struct{} { return g.reached }

// Release lets steps pass. It may be called more than once.
func (g *Gate) Release() { g.releaseGuard.Do(func() { close(g.release) }) }

func (g *Gate) wait(ctx context.Context) error {
	g.arrive.Do(func() { close(g.reached) })
	select {
	case <-g.release:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait at the gate: %w", ctx.Err())
	}
}

// Fault is what goes wrong at a step: it waits at Gate, then panics with Panic,
// then returns Err, for the fields that are set.
type Fault struct {
	Gate  *Gate
	Panic any
	Err   error
}

type faultKey struct{ machine, step string }

// World is where fake machines live. The zero value is empty and ready to use.
// It is safe for use by several goroutines.
type World struct {
	mu      sync.Mutex
	vms     map[string]core.StateID // by ID
	created int
	faults  map[faultKey]Fault
	log     map[string][]string // by machine name
	changes map[string]int
	told    map[faultKey]Told // by machine name and action
	sshInfo *core.SSHInfo

	// Needs is what a fake machine takes of the host, which "up" is checked
	// for before the machine is made. Set it before a run.
	Needs hostcheck.Size

	snapshots map[string][]string // by ID, in the order taken
	ports     []core.ForwardedPort
}

// Told is what a command put into the run of an action.
type Told struct {
	ForceHalt, KeepOnError, IgnoreDiskSpace, NoProvision bool
	ForceProvision                                       bool
	// ProvisionWith holds the names of --provision-with, joined by ",".
	ProvisionWith string
	// Snapshot is what a snapshot action is about.
	Snapshot core.SnapshotRequest
}

// Told returns what the last run of the action on the machine was told. The
// second result is false if the action never ran a step.
func (w *World) Told(machine, action string) (Told, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	t, ok := w.told[faultKey{machine, action}]
	return t, ok
}

// SetPorts sets the ports that every machine forwards.
func (w *World) SetPorts(ports ...core.ForwardedPort) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ports = slices.Clone(ports)
}

// Snapshots returns the snapshots of the machine with this ID.
func (w *World) Snapshots(id string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.snapshots[id])
}

// SetSnapshots replaces the snapshots of the machine with this ID.
func (w *World) SetSnapshots(id string, names ...string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.snapshots == nil {
		w.snapshots = map[string][]string{}
	}
	w.snapshots[id] = slices.Clone(names)
}

// SetSSHInfo replaces what running machines say about SSH. Nil restores it.
func (w *World) SetSSHInfo(info *core.SSHInfo) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sshInfo = info
}

func (w *World) tell(machine string, r *action.Run) Told {
	var t Told
	t.ForceHalt, _ = core.ForceHaltKey.Get(r)
	t.KeepOnError, _ = core.KeepOnErrorKey.Get(r)
	t.IgnoreDiskSpace, _ = core.IgnoreDiskSpaceKey.Get(r)
	request, _ := core.ProvisionKey.Get(r)
	t.NoProvision = request.Mode == core.ProvisionDisabled
	t.ForceProvision = request.Mode == core.ProvisionForced
	t.ProvisionWith = strings.Join(request.Only, ",")
	t.Snapshot, _ = core.SnapshotKey.Get(r)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.told == nil {
		w.told = map[faultKey]Told{}
	}
	w.told[faultKey{machine, string(r.Action)}] = t
	return t
}

// Inject sets the fault of a step for the named machine, or for every machine
// if the name is empty. The zero Fault removes it.
func (w *World) Inject(machine, step string, f Fault) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.faults == nil {
		w.faults = map[faultKey]Fault{}
	}
	w.faults[faultKey{machine, step}] = f
}

// Machines returns the state of every machine that exists, by ID.
func (w *World) Machines() map[string]core.StateID {
	w.mu.Lock()
	defer w.mu.Unlock()
	return maps.Clone(w.vms)
}

// Set changes a machine behind vgo's back. core.StateNotCreated removes it.
func (w *World) Set(id string, s core.StateID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s == core.StateNotCreated {
		delete(w.vms, id)
		return
	}
	if w.vms == nil {
		w.vms = map[string]core.StateID{}
	}
	w.vms[id] = s
}

// Log returns the steps run for the named machine, each rollback marked
// "recover".
func (w *World) Log(machine string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.log[machine])
}

// IDChanges returns how often a provider of the named machine was told that its
// ID changed.
func (w *World) IDChanges(machine string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.changes[machine]
}

// Descriptor describes a usable, defaultable provider of this world.
func (w *World) Descriptor(name string) core.ProviderDescriptor {
	return core.ProviderDescriptor{
		Name:        name,
		Priority:    5,
		BoxOptional: true,
		Defaultable: true,
		Usable:      func(context.Context) error { return nil },
		New: func(m core.MachineContext) (core.Provider, error) {
			return &provider{world: w, m: m}, nil
		},
	}
}

func (w *World) create() string {
	w.mu.Lock()
	w.created++
	id := fmt.Sprintf("fake-%d", w.created)
	w.mu.Unlock()
	w.Set(id, PowerOff)
	return id
}

func (w *World) state(id string) core.StateID {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s, ok := w.vms[id]; ok {
		return s
	}
	return core.StateNotCreated
}

func (w *World) note(machine, entry string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.log == nil {
		w.log = map[string][]string{}
	}
	w.log[machine] = append(w.log[machine], entry)
}

func (w *World) fault(ctx context.Context, machine, step string) error {
	w.mu.Lock()
	f, ok := w.faults[faultKey{machine, step}]
	if !ok {
		f = w.faults[faultKey{"", step}]
	}
	w.mu.Unlock()
	if f.Gate != nil {
		if err := f.Gate.wait(ctx); err != nil {
			return err
		}
	}
	if f.Panic != nil {
		panic(f.Panic)
	}
	return f.Err
}

type provider struct {
	world *World
	m     core.MachineContext
}

func (p *provider) MachineIDChanged() {
	p.world.mu.Lock()
	defer p.world.mu.Unlock()
	if p.world.changes == nil {
		p.world.changes = map[string]int{}
	}
	p.world.changes[p.m.Name()]++
}

func (p *provider) State(ctx context.Context) (core.State, error) {
	if err := p.world.fault(ctx, p.m.Name(), StepState); err != nil {
		return core.State{}, err
	}
	s := p.world.state(p.m.ID())
	short := string(s)
	if s == core.StateNotCreated {
		short = "not created"
	}
	return core.State{ID: s, Short: short, Long: "The fake machine is " + short + "."}, nil
}

func (p *provider) SSHInfo(context.Context) (*core.SSHInfo, error) {
	if p.world.state(p.m.ID()) != Running {
		return nil, nil
	}
	p.world.mu.Lock()
	defer p.world.mu.Unlock()
	if p.world.sshInfo != nil {
		info := *p.world.sshInfo
		info.PrivateKeyPaths = slices.Clone(info.PrivateKeyPaths)
		return &info, nil
	}
	return &core.SSHInfo{Host: "127.0.0.1", Port: 2222, Username: "vagrant"}, nil
}

var (
	_ core.Snapshotter = (*provider)(nil)
	_ core.PortLister  = (*provider)(nil)
)

// Snapshots implements core.Snapshotter.
func (p *provider) Snapshots(context.Context) ([]string, error) {
	if p.world.state(p.m.ID()) == core.StateNotCreated {
		return nil, nil
	}
	return p.world.Snapshots(p.m.ID()), nil
}

// ForwardedPorts implements core.PortLister. As VirtualBox does, a machine that
// is off still has its rules.
func (p *provider) ForwardedPorts(context.Context) ([]core.ForwardedPort, error) {
	if p.world.state(p.m.ID()) == core.StateNotCreated {
		return nil, nil
	}
	p.world.mu.Lock()
	defer p.world.mu.Unlock()
	return slices.Clone(p.world.ports), nil
}

// LoopbackPort implements core.LoopbackForwarder with the ports of SetPorts.
func (p *provider) LoopbackPort(_ context.Context, guest int) (int, bool, error) {
	if p.world.state(p.m.ID()) != Running {
		return 0, false, nil
	}
	p.world.mu.Lock()
	defer p.world.mu.Unlock()
	for _, f := range p.world.ports {
		if f.Guest == guest {
			return f.Host, true, nil
		}
	}
	return 0, true, nil
}

func (p *provider) Action(name action.Name) (action.Chain, bool) {
	w := p.world
	switch name {
	case "up":
		return action.Chain{
			w.step(StepValidate, nil),
			w.step(StepImport, w.importMachine),
			w.step(StepBoot, w.move(PowerOff, Running)),
			w.step(StepReady, nil),
		}, true
	case "halt":
		return action.Chain{
			w.step(StepShutdown, w.move(Running, PowerOff)),
			w.step(StepHalted, nil),
		}, true
	case "destroy":
		return action.Chain{
			w.step(StepPowerOff, w.move(Running, PowerOff)),
			w.step(StepDelete, w.deleteMachine),
		}, true
	case "provision":
		return action.Chain{w.step(StepProvision, nil)}, true
	case "reload":
		return action.Chain{
			w.step(StepReloadHalt, w.move(Running, PowerOff)),
			w.step(StepReloadBoot, w.move(PowerOff, Running)),
		}, true
	case "suspend":
		return action.Chain{w.step(StepSuspend, w.move(Running, Saved))}, true
	case "resume":
		return action.Chain{w.step(StepResume, w.move(Saved, Running))}, true
	case "snapshot_save":
		return action.Chain{w.step(StepSnapshotSave, w.saveSnapshot)}, true
	case "snapshot_restore":
		return action.Chain{w.step(StepSnapshotRestore, w.restoreSnapshot)}, true
	case "snapshot_delete":
		return action.Chain{w.step(StepSnapshotDelete, w.deleteSnapshot)}, true
	case "package":
		return action.Chain{w.step(StepPackage, nil)}, true
	}
	return nil, false
}

// The snapshot steps read the request that tell recorded for their action.
func (w *World) requested(m *core.Machine, action string) core.SnapshotRequest {
	t, _ := w.Told(m.Name(), action)
	return t.Snapshot
}

func (w *World) saveSnapshot(_ context.Context, m *core.Machine) (undo, error) {
	name, id := w.requested(m, "snapshot_save").Name, m.ID()
	if w.state(id) == core.StateNotCreated {
		return nil, nil
	}
	taken := w.Snapshots(id)
	if name == "" || slices.Contains(taken, name) {
		return nil, fmt.Errorf("fake snapshot save: the name %q cannot be used", name)
	}
	w.SetSnapshots(id, append(taken, name)...)
	return nil, nil
}

// restoreSnapshot leaves the machine running, or off with NoStart, and removes
// the snapshot with Delete.
func (w *World) restoreSnapshot(_ context.Context, m *core.Machine) (undo, error) {
	request, id := w.requested(m, "snapshot_restore"), m.ID()
	if !slices.Contains(w.Snapshots(id), request.Name) {
		return nil, fmt.Errorf("fake snapshot restore: there is no snapshot %q", request.Name)
	}
	state := Running
	if request.NoStart {
		state = PowerOff
	}
	w.Set(id, state)
	if request.Delete {
		return nil, w.removeSnapshot(id, request.Name)
	}
	return nil, nil
}

func (w *World) deleteSnapshot(_ context.Context, m *core.Machine) (undo, error) {
	return nil, w.removeSnapshot(m.ID(), w.requested(m, "snapshot_delete").Name)
}

func (w *World) removeSnapshot(id, name string) error {
	taken := w.Snapshots(id)
	at := slices.Index(taken, name)
	if at < 0 {
		return fmt.Errorf("fake snapshot delete: there is no snapshot %q", name)
	}
	w.SetSnapshots(id, slices.Delete(taken, at, at+1)...)
	return nil
}

// undo reverses what one pass through a step did.
type undo func(ctx context.Context) error

type work func(ctx context.Context, m *core.Machine) (undo, error)

func (w *World) importMachine(ctx context.Context, m *core.Machine) (undo, error) {
	if w.state(m.ID()) != core.StateNotCreated {
		return nil, nil
	}
	id := w.create()
	remove := func(ctx context.Context) error {
		w.Set(id, core.StateNotCreated)
		return m.SetID(ctx, "")
	}
	return remove, m.SetID(ctx, id)
}

// move changes a machine that is in the state from, and back on rollback.
func (w *World) move(from, to core.StateID) work {
	return func(_ context.Context, m *core.Machine) (undo, error) {
		id := m.ID()
		if w.state(id) != from {
			return nil, nil
		}
		w.Set(id, to)
		return func(context.Context) error {
			if w.state(id) == to {
				w.Set(id, from)
			}
			return nil
		}, nil
	}
}

func (w *World) deleteMachine(ctx context.Context, m *core.Machine) (undo, error) {
	if m.ID() == "" {
		return nil, nil
	}
	w.SetSnapshots(m.ID())
	w.Set(m.ID(), core.StateNotCreated)
	return nil, m.SetID(ctx, "")
}

func (w *World) step(id string, do work) action.Step {
	return action.Step{ID: id, New: func() action.Middleware { return &middleware{world: w, id: id, do: do} }}
}

type middleware struct {
	world *World
	id    string
	do    work
	undo  undo
	told  Told
}

func (s *middleware) Call(ctx context.Context, r *action.Run, next action.Next) error {
	m, ok := core.MachineKey.Get(r)
	if !ok {
		return errors.New("fake step: the run has no machine")
	}
	s.told = s.world.tell(m.Name(), r)
	if budget, ok := core.ResourcesKey.Get(r); ok && s.id == StepImport {
		if _, err := budget.Admit(ctx, m.UI(), s.world.Needs, false); err != nil {
			return err //nolint:wrapcheck // already a message for the user
		}
	}
	if s.do != nil {
		var err error
		if s.undo, err = s.do(ctx, m); err != nil {
			return err
		}
	}
	s.world.note(m.Name(), s.id)
	if err := s.world.fault(ctx, m.Name(), s.id); err != nil {
		return err
	}
	return next(ctx)
}

func (s *middleware) Recover(ctx context.Context, r *action.Run, _ error) {
	if m, ok := core.MachineKey.Get(r); ok {
		s.world.note(m.Name(), "recover "+s.id)
	}
	// A failed up keeps the machine when it was told to.
	if s.undo == nil || (s.id == StepImport && s.told.KeepOnError) {
		return
	}
	if err := s.undo(ctx); err != nil {
		r.UI.Error(fmt.Sprintf("Rolling back %s failed: %v", s.id, err))
	}
}

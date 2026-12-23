// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/trigger"
	"github.com/NoobforAl/vgo/internal/ui"
)

const (
	indexIDFile = "index_uuid"
	creatorFile = "creator_uid"
	// preparing is the indexed state of a machine whose action has not ended.
	preparing = "preparing"
	// bookkeeping bounds the work of keeping the state right, which goes on
	// after the context of an action is cancelled.
	bookkeeping = time.Minute
	// stateLock is held while what is stored about a machine changes. It is
	// not the action lock, so that asking for a state never makes an action
	// fail. It is held only briefly.
	stateLock = "machine-state"
)

// Machine is one machine with one provider. It is safe for use by several
// goroutines.
type Machine struct {
	env    *Environment
	name   string
	desc   ProviderDescriptor
	config *config.Config
	data   *state.Machine
	ui     ui.UI
	impl   Provider

	mu      sync.RWMutex
	id      string
	indexID string
}

var _ MachineContext = (*Machine)(nil)

// Name returns the name of the machine.
func (m *Machine) Name() string { return m.name }

// ProviderName returns the name of the provider of the machine.
func (m *Machine) ProviderName() string { return m.desc.Name }

// Descriptor describes the provider of the machine.
func (m *Machine) Descriptor() ProviderDescriptor { return m.desc }

// Provider returns the provider of the machine.
func (m *Machine) Provider() Provider { return m.impl }

// Config returns the configuration of the machine, with the overrides of its
// provider. Callers must not change it.
func (m *Machine) Config() *config.Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.config
}

// ReloadConfig resolves the configuration again, which is needed after a box was
// added: the Vagrantfile inside it is the lowest layer of the configuration.
func (m *Machine) ReloadConfig() error {
	cfg, err := m.env.reloadConfig(m.name, m.desc.Name)
	if err != nil {
		return fmt.Errorf("reload the configuration of machine %q: %w", m.name, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.config = cfg
	return nil
}

// UI returns a UI that marks its messages as belonging to the machine.
func (m *Machine) UI() ui.UI { return m.ui }

// Data returns the data directory of the machine.
func (m *Machine) Data() *state.Machine { return m.data }

// ProjectDir returns the directory of the project.
func (m *Machine) ProjectDir() string { return m.env.opts.Project.Root }

// ID returns the provider's ID of the machine, or "" if it has none.
func (m *Machine) ID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.id
}

// IndexID returns the ID of the machine in the global index, or "".
func (m *Machine) IndexID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.indexID
}

func (m *Machine) setIDs(id, indexID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.id, m.indexID = id, indexID
}

// readIDs reads both IDs from the data directory.
func (m *Machine) readIDs() (id, indexID string, err error) {
	if id, err = m.data.ID(); err != nil {
		return "", "", err
	}
	raw, err := m.data.ReadFile(indexIDFile)
	if errors.Is(err, fs.ErrNotExist) {
		return id, "", nil
	}
	if err != nil {
		return "", "", err
	}
	// Anything but an index ID would be looked up as a prefix of one.
	indexID = strings.TrimSpace(string(raw))
	if decoded, err := hex.DecodeString(indexID); err != nil || len(decoded) != 16 {
		indexID = ""
	}
	return id, indexID, nil
}

// reload takes the IDs from disk, where another process may have changed them.
func (m *Machine) reload() error {
	id, indexID, err := m.readIDs()
	if err != nil {
		return err
	}
	changed := id != m.ID()
	m.setIDs(id, indexID)
	if changed {
		m.impl.MachineIDChanged()
	}
	return nil
}

// SetID records the provider's ID of the machine and enters the machine in the
// global index. An empty id says that the machine no longer exists: its index
// entry and its data directory are removed. Providers call it from the steps of
// an action.
func (m *Machine) SetID(ctx context.Context, id string) error {
	// A step that was cancelled has still created or removed the machine.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bookkeeping)
	defer cancel()

	err := m.exclusive(ctx, func() error {
		if id == "" {
			return m.forget(ctx)
		}
		return m.record(ctx, id)
	})
	m.impl.MachineIDChanged()
	if err != nil {
		return fmt.Errorf("set the ID of machine %q: %w", m.name, err)
	}
	return nil
}

// exclusive runs change while no other goroutine or run of vgo changes what is
// stored about a machine. change must not call the provider, which may come back
// here.
func (m *Machine) exclusive(ctx context.Context, change func() error) (err error) {
	lock, err := m.env.opts.Home.Lock(ctx, stateLock)
	if err != nil {
		return err
	}
	defer func() {
		if unlockErr := lock.Unlock(); unlockErr != nil {
			err = errors.Join(err, unlockErr)
		}
	}()
	return change()
}

// record saves a new ID. The caller is inside exclusive.
func (m *Machine) record(ctx context.Context, id string) error {
	if err := m.data.SetID(id); err != nil {
		return err
	}
	m.setIDs(id, m.IndexID())
	// Vagrant records user 0 on Windows, where there are no user IDs.
	if err := m.data.WriteFile(creatorFile, []byte(strconv.Itoa(max(os.Getuid(), 0)))); err != nil {
		return err
	}
	return m.index(ctx, "")
}

// forget removes everything about a machine that is gone. The index goes first:
// if that fails, the ID is still there for another try. The caller is inside
// exclusive.
func (m *Machine) forget(ctx context.Context) error {
	entries, err := m.indexEntries()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := m.env.opts.Home.Index().Delete(ctx, e.ID); err != nil {
			return err
		}
	}
	if err := m.data.Delete(); err != nil {
		return err
	}
	m.setIDs("", "")
	return nil
}

// indexEntries returns the entries of this machine: the one it names, and any
// left behind by a run that stopped before it could name it.
func (m *Machine) indexEntries() ([]state.Entry, error) {
	all, err := m.env.opts.Home.Index().List()
	if err != nil {
		return nil, err
	}
	own := m.IndexID()
	return slices.DeleteFunc(all, func(e state.Entry) bool {
		return e.ID != own && (e.Name != m.name || e.Provider != m.desc.Name ||
			e.DotfileDir != m.env.opts.State.Dir())
	}), nil
}

// index makes the global index show the machine in the given state. An empty
// state keeps the one it has. The caller is inside exclusive.
func (m *Machine) index(ctx context.Context, stateText string) error {
	entries, err := m.indexEntries()
	if err != nil {
		return err
	}
	own := m.IndexID()
	entry := state.Entry{ID: own, State: preparing}
	for _, e := range entries {
		if entry.ID == "" || e.ID == entry.ID {
			entry = e
		}
	}
	found := slices.ContainsFunc(entries, func(e state.Entry) bool { return e.ID == entry.ID })
	if found && entry.ID == own && (stateText == "" || stateText == entry.State) {
		return nil
	}

	if stateText != "" {
		entry.State = stateText
	}
	entry.Name, entry.Provider = m.name, m.desc.Name
	entry.ProjectDir, entry.DotfileDir = m.ProjectDir(), m.env.opts.State.Dir()
	entry.VagrantfileName = m.env.projectFileName()
	stored, err := m.env.opts.Home.Index().Set(ctx, entry)
	if err != nil {
		return err
	}
	if stored.ID != own {
		if err := m.data.WriteFile(indexIDFile, []byte(stored.ID)); err != nil {
			return err
		}
		m.setIDs(m.ID(), stored.ID)
	}
	return nil
}

// State asks the provider about the machine and brings its entry in the global
// index up to date.
func (m *Machine) State(ctx context.Context) (State, error) {
	st, err := m.impl.State(ctx)
	if err != nil {
		return State{}, fmt.Errorf("find the state of machine %q: %w", m.name, err)
	}
	if err := m.cacheState(ctx, st); err != nil {
		return st, fmt.Errorf("update the machine index for %q: %w", m.name, err)
	}
	return st, nil
}

func (m *Machine) cacheState(ctx context.Context, st State) error {
	id, indexID := m.ID(), m.IndexID()
	if id == "" {
		return nil
	}
	if indexID != "" {
		e, ok, err := m.env.opts.Home.Index().Get(indexID)
		if err != nil || (ok && e.State == st.Short) {
			return err
		}
	}
	// Vagrant brings a lost entry back only for a machine that exists.
	if st.ID == StateNotCreated && indexID == "" {
		return nil
	}

	return m.exclusive(ctx, func() error {
		// The machine may have been destroyed since the provider was asked.
		stored, storedIndexID, err := m.readIDs()
		if err != nil || stored != id {
			return err
		}
		m.setIDs(stored, storedIndexID)
		return m.index(ctx, st.Short)
	})
}

// sync makes the stored ID and the index agree with what the provider says. It
// runs only while the action lock is held.
func (m *Machine) sync(ctx context.Context) error {
	st, err := m.impl.State(ctx)
	if err != nil {
		return fmt.Errorf("find the state of machine %q: %w", m.name, err)
	}
	if st.ID == StateNotCreated {
		if m.ID() == "" && m.IndexID() == "" {
			return nil
		}
		return m.SetID(ctx, "")
	}
	if m.ID() == "" {
		return nil
	}
	if err := m.exclusive(ctx, func() error { return m.index(ctx, st.Short) }); err != nil {
		return fmt.Errorf("update the machine index for %q: %w", m.name, err)
	}
	return nil
}

// Action runs the named action of the provider on the machine. Only one action
// at a time may run on a machine, in this process or another, so a step must not
// call Action on its own machine. As in Vagrant, actions whose name starts with
// "ssh" take no lock, and they leave the stored state alone.
//
// The setup functions put what the caller wants the steps to know into the Run.
func (m *Machine) Action(ctx context.Context, name action.Name, setup ...func(*action.Run)) (err error) {
	select {
	case <-m.env.opts.Interrupt:
		return action.ErrInterrupted
	default:
	}
	if ctx.Err() != nil {
		return action.ErrInterrupted.Wrap(ctx.Err())
	}

	locked := !strings.HasPrefix(string(name), "ssh")
	if locked {
		lock, lockErr := m.env.opts.Home.TryLockMachine(m.data, string(name))
		if lockErr != nil {
			return lockErr
		}
		defer func() {
			if unlockErr := lock.Unlock(); unlockErr != nil {
				err = errors.Join(err, unlockErr)
			}
		}()
	}

	if err = m.checkStillOurs(); err != nil {
		return err
	}
	chain, ok := m.impl.Action(name)
	if !ok {
		return ErrUnsupportedAction.With("action", name).With("provider", m.desc.Name).With("name", m.name)
	}
	if locked {
		// The machine may have been removed behind vgo's back.
		if err = m.sync(ctx); err != nil {
			return err
		}
	}

	run := &action.Run{Action: name, UI: m.ui}
	MachineKey.Set(run, m)
	for _, f := range setup {
		f(run)
	}
	m.ui.Machine("action", string(name), "start")
	// A trigger that fails or aborts keeps the action from running.
	if err = m.fireTriggers(ctx, trigger.Before, name); err != nil {
		return err
	}
	runner := action.Runner{Interrupt: m.env.opts.Interrupt, Hooks: m.env.hooks, Logger: m.env.opts.Logger.With("machine", m.Name())}
	err = runner.Run(ctx, run, chain)

	if locked {
		syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bookkeeping)
		defer cancel()
		switch syncErr := m.sync(syncCtx); {
		case syncErr == nil:
		case err == nil:
			err = syncErr
		default:
			// The failure of the action is what the caller needs to see.
			m.ui.Error(syncErr.Error())
		}
	}
	// Only an action that went well is followed by its triggers. Their failure
	// is reported, but what the action did is kept.
	if err == nil {
		err = m.fireTriggers(ctx, trigger.After, name)
	}
	if err == nil {
		m.ui.Machine("action", string(name), "end")
	}
	return err
}

// checkStillOurs reloads the IDs and refuses to go on if the machine now exists
// with another provider.
func (m *Machine) checkStillOurs() error {
	if err := m.reload(); err != nil {
		return err
	}
	if m.ID() != "" {
		return nil
	}
	active, err := m.env.activeProviders(m.name)
	if err != nil {
		return err
	}
	if len(active) > 0 && !slices.Contains(active, m.desc.Name) {
		return ErrActiveDifferentProvider.With("name", m.name).
			With("active_provider", active[0]).With("requested_provider", m.desc.Name)
	}
	return nil
}

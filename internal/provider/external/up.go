// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package external

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// foundKey is the state in which an action found the machine.
var foundKey = action.NewKey[sdk.MachineState]()

func whenFound(name string, state sdk.MachineState, then, otherwise action.Chain) action.Step {
	return branchOn(name, func(r *action.Run) bool {
		found, _ := foundKey.Get(r)
		return found == state
	}, then, otherwise)
}

// upChain is Vagrant's action_up, with action_start written out.
func (p *provider) upChain() action.Chain {
	return action.Chain{
		p.prepareUp(),
		whenFound("create_if_new", sdk.NotCreated, append(p.boxSteps(), p.create()), nil),
		p.checkOutdated(),
		p.goOn(),
	}
}

// goOn makes a machine run, as the state it was found in asks for.
func (p *provider) goOn() action.Step {
	return whenFound("start_running", sdk.Running,
		action.Chain{p.alreadyRunning(), p.connectRunning(), p.provision()},
		action.Chain{whenFound("start_suspended", sdk.Suspended, p.resumeSteps(), p.bootSteps())})
}

// bootSteps start a machine that is off.
func (p *provider) bootSteps() action.Chain {
	return action.Chain{
		p.prepareFolders(),
		p.start("Booting VM...", "start the machine",
			func(ctx context.Context, x Plugin, m *machine) error { return x.Start(ctx, m) }),
		p.waitForMachine(),
		p.setHostname(),
		p.enableFolders(),
		p.provision(),
	}
}

// resumeSteps let a suspended machine go on.
func (p *provider) resumeSteps() action.Chain {
	return action.Chain{
		p.start("Resuming suspended VM...", "resume the machine",
			func(ctx context.Context, x Plugin, m *machine) error { return x.Resume(ctx, m) }),
		p.waitForMachine(),
		p.provision(),
	}
}

// The phases of the progress of "up": to start the machine and to wait for it.
const phasesStart = 2

// prepareUp looks at the machine, refuses what cannot be done before anything is
// created, and shows the progress of the whole action.
func (p *provider) prepareUp() action.Step {
	return head("prepare_up", func(ctx context.Context, r *action.Run, next action.Next) error {
		s, err := open(r)
		if err != nil {
			return err
		}
		found, err := p.state(ctx)
		if err != nil {
			return err
		}
		foundKey.Set(r, found)
		boots := found == sdk.NotCreated || found == sdk.Stopped
		if err = p.checkConfiguration(ctx, s, request(r), boots); err != nil {
			return err
		}
		if found == sdk.Running {
			return next(ctx)
		}
		if boots {
			p.warnIgnored(s.m)
		}
		phases := int64(phasesStart)
		if found == sdk.NotCreated {
			phases++
			if p.takesBoxes() {
				phases++
			}
		}
		return p.showProgress(ctx, s, fmt.Sprintf("Bringing machine '%s' up", s.m.Name()), phases, next)
	})
}

// showProgress shows the phases of the steps that follow.
func (p *provider) showProgress(ctx context.Context, s *session, title string, phases int64, next action.Next) error {
	s.task = p.Progress.Start(title, phases, ui.Steps)
	err := next(ctx)
	if err == nil {
		s.done()
	}
	s.task.Finish(err)
	return err
}

func (p *provider) alreadyRunning() action.Step {
	return step("already_running", func(_ context.Context, _ *action.Run, s *session) error {
		s.m.UI().Output("VM is already running.")
		return nil
	})
}

// start makes the machine run.
func (p *provider) start(message, what string, work func(ctx context.Context, x Plugin, m *machine) error) action.Step {
	return step("start", func(ctx context.Context, _ *action.Run, s *session) error {
		s.phase("Booting")
		s.m.UI().Info(message)
		if err := p.do(ctx, what, work); err != nil {
			return err
		}
		s.started = true
		return nil
	})
}

// waitForMachine waits until the machine answers over SSH, then learns what runs
// in it and secures the login. The steps after it work in the machine over the
// same connection.
func (p *provider) waitForMachine() action.Step {
	return around("wait_for_communicator", func(ctx context.Context, _ *action.Run, s *session, next action.Next) error {
		s.phase("Waiting for the machine")
		cfg := s.m.Config()
		u := s.m.UI()
		u.Output("Waiting for machine to boot. This may take a few minutes...")
		c, err := p.Connect(s.m, p.SSHInfo)
		if err != nil {
			return fmt.Errorf("set up the connection to the machine: %w", err)
		}
		defer closeComm(s, c)

		timeout := time.Duration(cfg.VM.BootTimeout.V) * time.Second
		if err = p.awaitReady(ctx, c, timeout, sdk.Running); err != nil {
			return err
		}
		u.Output("Machine booted and ready!")

		guest, err := p.DetectGuest(ctx, c, cfg.VM.Guest.V)
		if err != nil {
			if cfg.SSH.InsertKey.V {
				return orInterrupted(ctx, fmt.Errorf("detect the guest system: %w", err))
			}
			u.Warn("The guest system could not be detected: " + err.Error())
			s.comm, s.guestErr, s.ready = c, err, true
			return next(ctx)
		}
		if err := p.SecureAccess(ctx, s.m, c, guest); err != nil {
			return orInterrupted(ctx, fmt.Errorf("secure the login of the machine: %w", err))
		}
		s.comm, s.guest, s.ready = c, guest, true
		return next(ctx)
	})
}

func (b *backend) wait(ctx context.Context) error {
	t := time.NewTimer(b.poll)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait: %w", ctx.Err())
	case <-t.C:
		return nil
	}
}

// awaitReady waits for the communicator, and gives up when the time is over,
// the machine leaves the state or the run is interrupted.
func (p *provider) awaitReady(ctx context.Context, c core.Communicator, timeout time.Duration, state sdk.MachineState) error {
	base, cancelBase := interruptible(ctx)
	defer cancelBase()
	wait, cancel := context.WithCancel(base)
	if timeout > 0 {
		wait, cancel = context.WithTimeout(base, timeout)
	}
	defer cancel()

	var (
		watcher sync.WaitGroup
		bad     sdk.MachineState
	)
	watcher.Go(func() {
		for p.wait(wait) == nil {
			// A question the plugin cannot answer just now is asked again.
			if got, err := p.state(wait); err == nil && got != state {
				bad = got
				cancel()
				return
			}
		}
	})
	err := c.WaitReady(wait)
	expired := errors.Is(wait.Err(), context.DeadlineExceeded)
	cancel()
	watcher.Wait()

	switch {
	case interrupted(ctx):
		return action.ErrInterrupted
	case bad != "":
		return ErrBootBadState.With("invalid", bad)
	case err == nil:
		return nil
	case expired:
		return ErrBootTimeout.Wrap(err)
	}
	return fmt.Errorf("wait for the machine: %w", err)
}

// made is the ID of a machine the plugin creates. The plugin gives it in the
// middle of a call.
type made struct {
	mu     sync.Mutex
	id     string
	closed bool
}

func (m *made) get() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.id
}

// close ends the time in which an ID is taken.
func (m *made) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
}

// longestID is more than any system needs.
const longestID = 512

func (m *made) set(ctx context.Context, id string, record func(ctx context.Context, id string) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.closed:
		return errors.New("the call to Create is over")
	case id == "" || len(id) > longestID || strings.TrimSpace(id) != id || strings.ContainsFunc(id, unicode.IsControl):
		return fmt.Errorf("%q cannot be the ID of a machine", id)
	case m.id == id:
		return nil
	case m.id != "":
		return fmt.Errorf("the machine has the ID %q already", m.id)
	}
	// Known also if it cannot be recorded, so that the machine is removed.
	m.id = id
	return record(ctx, id)
}

// createStep makes the machine, and takes it away again when "up" does not reach
// its end. A machine that has started and then fails with a reported error, such
// as a boot timeout, is kept to be looked at, and so is one that answered and
// then failed in any way but an interrupt. One that never started is removed.
type createStep struct {
	p *provider
	s *session // set by Call, for Recover
	// unsure says that the plugin was cut off before it gave an ID.
	unsure bool
}

func (p *provider) create() action.Step {
	return action.Step{ID: stepID("create"), New: func() action.Middleware { return &createStep{p: p} }}
}

// Call implements action.Middleware.
func (c *createStep) Call(ctx context.Context, r *action.Run, next action.Next) error {
	s, ok := sessionKey.Get(r)
	if !ok {
		return errNoSession
	}
	p := c.p
	if interrupted(ctx) {
		return action.ErrInterrupted
	}
	s.phase("Creating the machine")
	s.m.UI().Info("Creating the machine...")
	c.s = s
	// Writing a file is what makes the directory, marked as vgo's.
	if err := s.m.Data().WriteFile(createFile, nil); err != nil {
		return fmt.Errorf("make the data directory of the machine: %w", err)
	}
	if err := recordBox(s); err != nil {
		return err
	}
	wait, cancel := interruptible(ctx)
	defer cancel()
	err := p.call(wait, labour, "create the machine", func(m *machine) {
		if s.box != nil {
			m.box = &sdk.Box{Name: s.box.Name, Version: s.box.Version, Format: s.box.Provider, Dir: s.box.Dir}
		}
		m.created = func(ctx context.Context, id string) error { return s.made.set(ctx, id, s.m.SetID) }
	}, func(ctx context.Context, x Plugin, m *machine) error { return x.Create(ctx, m) })
	s.made.close()
	id := s.made.get()
	switch {
	case err != nil:
		c.unsure = interrupted(ctx) || !p.linked()
		return orInterrupted(ctx, err)
	case id == "":
		c.unsure = true
		return p.badAnswer("a new machine without an ID")
	case s.m.ID() != id:
		return p.badAnswer("a new machine with an ID that could not be recorded")
	}
	return next(ctx)
}

// recordBox writes down which box the machine is made from.
func recordBox(s *session) error {
	if s.box == nil {
		return nil
	}
	meta, err := json.Marshal(core.BoxMeta{
		Name: s.box.Name, Version: s.box.Version, Provider: s.box.Provider, Architecture: s.box.Architecture,
	})
	if err == nil {
		err = s.m.Data().WriteFile(core.BoxMetaFile, meta)
	}
	if err != nil {
		return fmt.Errorf("record the box of the machine: %w", err)
	}
	return nil
}

// Recover implements action.Recoverer.
func (c *createStep) Recover(ctx context.Context, r *action.Run, cause error) {
	s := c.s
	if s == nil {
		return
	}
	u := s.m.UI()
	id := s.made.get()
	if id == "" {
		if c.unsure {
			u.Warn(fmt.Sprintf("The plugin '%s' did not say whether it had begun to make a machine. If it had,\n"+
				"vgo cannot find what is left of it.", c.p.kind.Plugin))
		}
		if err := s.m.SetID(ctx, ""); err != nil {
			u.Error(fmt.Sprintf("vgo could not remove the data directory of the machine: %v", err))
		}
		return
	}
	if keepOnError(r) || (s.started && reported(cause)) || (s.ready && !abandoned(cause)) {
		u.Warn("The machine is kept. \"vgo destroy\" removes it.")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, c.p.tidy)
	defer cancel()
	if err := c.p.remove(ctx, s, id); err != nil {
		u.Error(fmt.Sprintf("vgo could not remove the machine it created (ID %s): %v\n"+
			"\"vgo destroy\" tries again.", id, err))
	}
}

// remove has the plugin destroy the machine with the ID, makes sure that it is
// gone, and forgets it.
func (p *provider) remove(ctx context.Context, s *session, id string) error {
	if err := core.CleanFolders(ctx, p.Folders, s.m); err != nil {
		return err
	}
	s.m.UI().Info("Destroying the machine...")
	name := func(m *machine) { m.id = id }
	wait, cancel := interruptible(ctx)
	defer cancel()
	err := p.call(wait, labour, "destroy the machine", name,
		func(ctx context.Context, x Plugin, m *machine) error { return x.Destroy(ctx, m) })
	if err != nil {
		return orInterrupted(ctx, err)
	}
	var left sdk.MachineState
	err = p.call(ctx, question, "say what the machine is doing", name,
		func(ctx context.Context, x Plugin, m *machine) (err error) {
			left, err = x.State(ctx, m)
			return err
		})
	if err != nil {
		return err
	}
	if left != sdk.NotCreated {
		return ErrStillThere.With("plugin", p.kind.Plugin).With("state", left)
	}
	return s.m.SetID(ctx, "")
}

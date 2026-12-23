// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
)

const notCreatedMessage = "VM not created. Moving on..."

// haltChain is Vagrant's action_halt.
func (p *provider) haltChain() action.Chain {
	return append(action.Chain{p.prepareExisting("prepare_halt")}, p.stopSteps()...)
}

// stopSteps turn the machine off, whatever it is doing.
func (p *provider) stopSteps() action.Chain {
	return action.Chain{
		p.discardState(),
		p.unpauseToHalt(),
		p.gracefulHalt(),
		p.forcedHalt(),
	}
}

// destroyChain is Vagrant's action_destroy. The command asks the user first.
func (p *provider) destroyChain() action.Chain {
	chain := action.Chain{p.prepareExisting("prepare_halt"), p.refuseClones()}
	return append(append(chain, p.stopSteps()...), p.destroy())
}

// openExisting opens a session for a machine that is there, and returns its
// state. Without a machine it says so and returns no session.
func (p *provider) openExisting(ctx context.Context, r *action.Run) (*session, string, error) {
	s, err := p.open(ctx, r)
	if err != nil {
		return nil, "", err
	}
	state, err := p.State(ctx)
	if err != nil {
		return nil, "", err
	}
	switch {
	case state.ID == core.StateNotCreated:
		s.m.UI().Info(notCreatedMessage)
		return nil, "", nil
	case string(state.ID) == stateInaccessible:
		return nil, "", ErrInaccessible
	}
	return s, string(state.ID), nil
}

// prepareExisting ends the chain when there is no machine.
func (p *provider) prepareExisting(name string) action.Step {
	return action.Step{ID: stepID(name), New: func() action.Middleware {
		return middleware(func(ctx context.Context, r *action.Run, next action.Next) error {
			s, _, err := p.openExisting(ctx, r)
			if err != nil || s == nil {
				return err
			}
			return next(ctx)
		})
	}}
}

// current returns the state of the machine of the session.
func (s *session) current(ctx context.Context) (string, error) {
	info, err := s.d.Info(ctx, s.id())
	if err != nil {
		return "", err
	}
	return vmState(info), nil
}

// whenState runs work when the machine is in one of the states.
func whenState(name string, states []string, work func(ctx context.Context, s *session) error) action.Step {
	return step(name, func(ctx context.Context, _ *action.Run, s *session) error {
		state, err := s.current(ctx)
		if err != nil || !is(state, states...) {
			return err
		}
		return work(ctx, s)
	})
}

func (p *provider) discardState() action.Step {
	return whenState("discard_state", []string{stateSaved, stateAbortedSaved}, func(ctx context.Context, s *session) error {
		s.m.UI().Info("Discarding saved state of VM...")
		return s.d.DiscardState(ctx, s.id())
	})
}

func (p *provider) unpauseToHalt() action.Step {
	return whenState("resume", []string{statePaused}, func(ctx context.Context, s *session) error {
		s.m.UI().Info("Unpausing the VM...")
		return s.d.Resume(ctx, s.id())
	})
}

// gracefulHalt asks the guest to shut down and waits for it. Failing is not an
// error: the step after it turns the machine off.
func (p *provider) gracefulHalt() action.Step {
	return step("graceful_halt", func(ctx context.Context, r *action.Run, s *session) error {
		if force, _ := core.ForceHaltKey.Get(r); force {
			return nil
		}
		state, err := s.current(ctx)
		if err != nil || state != stateRunning {
			return err
		}
		u := s.m.UI()
		if noCommunicator(s.m.Config()) {
			u.Warn("The machine uses the 'none' communicator, so vgo cannot ask it to shut\n" +
				"down. Its power is cut instead.")
			return nil
		}
		u.Output("Attempting graceful shutdown of VM...")

		wait, cancel := interruptible(ctx)
		defer cancel()
		asked := p.askToHalt(wait, s)
		if interrupted(ctx) {
			return action.ErrInterrupted
		}
		if !asked {
			return nil
		}
		timeout := time.Duration(s.m.Config().VM.GracefulHaltTimeout.V) * time.Second
		return orInterrupted(ctx, p.awaitPoweroff(wait, s, timeout))
	})
}

// askToHalt tells the guest to shut down and reports whether it could.
func (p *provider) askToHalt(ctx context.Context, s *session) bool {
	u := s.m.UI()
	notReady := func(cause error) bool {
		how := "SSH"
		if s.m.Config().UsesWinRM() {
			how = "WinRM"
		}
		message := "Guest communication could not be established! This is usually because\n" +
			how + " is not running, the authentication information was changed,\n" +
			"or some other networking issue. vgo will force halt, if capable."
		if cause != nil {
			message += "\n" + cause.Error()
		}
		u.Detail(message)
		return false
	}
	c, err := p.connect(s.m)
	if err != nil {
		return notReady(err)
	}
	defer func() {
		if closeErr := c.Close(); closeErr != nil {
			u.Detail("Closing the connection to the machine: " + closeErr.Error())
		}
	}()
	ready, err := c.Ready(ctx)
	if err != nil || !ready {
		return notReady(err)
	}
	guest, err := p.DetectGuest(ctx, c, s.m.Config().VM.Guest.V)
	if err == nil {
		err = guest.Halt(ctx, c)
	}
	if err != nil {
		u.Warn(fmt.Sprintf("The graceful shutdown failed: %v", err))
		return false
	}
	return true
}

// awaitPoweroff waits until the machine is off or the time is over.
func (p *provider) awaitPoweroff(ctx context.Context, s *session, timeout time.Duration) error {
	deadline := p.host.now().Add(timeout)
	for {
		state, err := s.current(ctx)
		switch {
		case errors.Is(err, driver.ErrVMNotFound):
			return err
		case err == nil && state == statePoweroff:
			return nil
		case timeout > 0 && !p.host.now().Before(deadline):
			return nil
		}
		if err := p.host.wait(ctx, p.host.poll); err != nil {
			return err
		}
	}
}

func (p *provider) forcedHalt() action.Step {
	running := []string{stateRunning, stateGuru, stateStarting, "stuck"}
	return whenState("forced_halt", running, func(ctx context.Context, s *session) error {
		s.m.UI().Info("Forcing shutdown of VM...")
		if err := s.d.PowerOff(ctx, s.id()); err != nil {
			return err
		}
		// VirtualBox keeps the machine locked for a moment.
		return p.host.wait(ctx, p.host.poll)
	})
}

// destroy deletes the machine whose ID vgo recorded, and no other.
func (p *provider) destroy() action.Step {
	return step("destroy", func(ctx context.Context, _ *action.Run, s *session) error {
		if err := core.CleanFolders(ctx, p.Folders, s.m); err != nil {
			return err
		}
		s.m.UI().Info("Destroying VM and associated drives...")
		// Read first: the record goes with the data of the machine. One that
		// cannot be read does not keep the machine from being destroyed.
		disks, err := loadDisks(s)
		if err != nil {
			s.m.UI().Warn("Disks that are not attached are not looked for: " + err.Error())
		}
		if err := s.d.Delete(ctx, s.id()); err != nil && !errors.Is(err, driver.ErrVMNotFound) {
			return err
		}
		deleteDetached(ctx, s, disks)
		return s.m.SetID(ctx, "")
	})
}

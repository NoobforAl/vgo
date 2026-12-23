// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package hyperv

import (
	"context"
	"fmt"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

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
	return append(p.haltChain(), p.destroy())
}

// openExisting opens a session for a machine that is there, and returns its
// state. Without a machine it says so and returns no session.
func (p *provider) openExisting(ctx context.Context, r *action.Run) (*session, string, error) {
	s, err := open(r)
	if err != nil {
		return nil, "", err
	}
	got, err := p.status(ctx, false)
	if err != nil {
		return nil, "", err
	}
	if got.State == string(core.StateNotCreated) {
		s.m.UI().Info(notCreatedMessage)
		return nil, "", nil
	}
	return s, got.State, nil
}

// prepareExisting ends the chain when there is no machine.
func (p *provider) prepareExisting(name string) action.Step {
	return head(name, func(ctx context.Context, r *action.Run, next action.Next) error {
		s, _, err := p.openExisting(ctx, r)
		if err != nil || s == nil {
			return err
		}
		return next(ctx)
	})
}

// whenState runs work when the machine is in one of the states.
func (p *provider) whenState(name string, states []string, work func(ctx context.Context, s *session) error) action.Step {
	return step(name, func(ctx context.Context, _ *action.Run, s *session) error {
		got, err := p.status(ctx, false)
		if err != nil || !is(got.State, states...) {
			return err
		}
		return work(ctx, s)
	})
}

func (p *provider) discardState() action.Step {
	return p.whenState("discard_state", []string{stateSaved}, func(ctx context.Context, s *session) error {
		s.m.UI().Info("Discarding saved state of VM...")
		return p.power(ctx, s.m.ID(), powerDiscard)
	})
}

func (p *provider) unpauseToHalt() action.Step {
	return p.whenState("resume", []string{statePaused}, func(ctx context.Context, s *session) error {
		s.m.UI().Info("Unpausing the VM...")
		return p.power(ctx, s.m.ID(), powerResume)
	})
}

// gracefulHalt asks the guest to shut down and waits for it. Failing is not an
// error: the step after it turns the machine off.
func (p *provider) gracefulHalt() action.Step {
	return step("graceful_halt", func(ctx context.Context, r *action.Run, s *session) error {
		if force, _ := core.ForceHaltKey.Get(r); force {
			return nil
		}
		got, err := p.status(ctx, false)
		if err != nil || got.State != stateRunning {
			return err
		}
		s.m.UI().Output("Attempting graceful shutdown of VM...")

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
		return orInterrupted(ctx, p.awaitOff(wait, timeout))
	})
}

// askToHalt tells the guest to shut down and reports whether it could.
func (p *provider) askToHalt(ctx context.Context, s *session) bool {
	u := s.m.UI()
	notReady := func(cause error) bool {
		message := "Guest communication could not be established! This is usually because\n" +
			"SSH is not running, the authentication information was changed,\n" +
			"or some other networking issue. vgo will force halt, if capable."
		if cause != nil {
			message += "\n" + cause.Error()
		}
		u.Detail(message)
		return false
	}
	c, err := p.Connect(s.m, p.SSHInfo)
	if err != nil {
		return notReady(err)
	}
	defer closeComm(s, c)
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

// awaitOff waits until the machine is off or the time is over.
func (p *provider) awaitOff(ctx context.Context, timeout time.Duration) error {
	deadline := p.host.now().Add(timeout)
	for {
		got, err := p.status(ctx, false)
		switch {
		case err == nil && got.State == stateOff:
			return nil
		case timeout > 0 && !p.host.now().Before(deadline):
			return nil
		}
		if err := p.host.wait(ctx, p.host.poll); err != nil {
			return err
		}
	}
}

// forcedHalt cuts the power of a machine that is not off.
func (p *provider) forcedHalt() action.Step {
	return step("forced_halt", func(ctx context.Context, _ *action.Run, s *session) error {
		got, err := p.status(ctx, false)
		if err != nil || is(got.State, stateOff, "offcritical", string(core.StateNotCreated)) {
			return err
		}
		s.m.UI().Info("Forcing shutdown of VM...")
		return p.power(ctx, s.m.ID(), powerTurnOff)
	})
}

// destroy deletes the machine whose ID vgo recorded, and no other. Its disks are
// in the data directory, which goes with the ID.
func (p *provider) destroy() action.Step {
	return step("destroy", func(ctx context.Context, _ *action.Run, s *session) error {
		if err := core.CleanFolders(ctx, p.Folders, s.m); err != nil {
			return err
		}
		s.m.UI().Info("Destroying VM and associated drives...")
		if err := p.power(ctx, s.m.ID(), powerDelete); err != nil {
			return fmt.Errorf("delete the machine: %w", err)
		}
		return s.m.SetID(ctx, "")
	})
}

// reloadChain is Vagrant's action_reload: the machine is halted and started
// again with the configuration as it is now, which is checked first.
func (p *provider) reloadChain() action.Chain {
	chain := append(action.Chain{p.prepareReload()}, p.stopSteps()...)
	chain = append(chain, p.checkOutdated())
	return append(chain, p.bootChain()...)
}

// prepareReload refuses, while the machine still runs, what could not be done
// after it has been halted.
func (p *provider) prepareReload() action.Step {
	return head("prepare_reload", func(ctx context.Context, r *action.Run, next action.Next) error {
		s, _, err := p.openExisting(ctx, r)
		if err != nil || s == nil {
			return err
		}
		if err := p.checkConfiguration(ctx, s, request(r), upStart{}); err != nil {
			return err
		}
		return p.showProgress(ctx, s, fmt.Sprintf("Reloading machine '%s'", s.m.Name()), phasesBoot, next)
	})
}

// suspendChain saves the state of the machine. Vagrant's Hyper-V provider pauses
// it instead, which a restart of the computer would lose.
func (p *provider) suspendChain() action.Chain {
	return action.Chain{p.prepareExisting("prepare_suspend"), p.suspend()}
}

func (p *provider) suspend() action.Step {
	return step("suspend", func(ctx context.Context, _ *action.Run, s *session) error {
		got, err := p.status(ctx, false)
		if err != nil {
			return err
		}
		u := s.m.UI()
		switch got.State {
		case stateRunning, statePaused:
			u.Info("Saving VM state and suspending execution...")
			return p.power(ctx, s.m.ID(), powerSave)
		case stateSaved:
			u.Info("The VM is already suspended.")
		default:
			u.Info(fmt.Sprintf("The VM is not running (its state is '%s'), so it was not suspended.", got.State))
		}
		return nil
	})
}

// resumeChain starts a saved machine or lets a paused one go on, and then runs
// the provisioners that are due.
func (p *provider) resumeChain() action.Chain {
	connect := action.Chain{p.connectRunning(), p.provision()}
	return action.Chain{
		p.prepareResume(),
		branchUp("resume_running", func(s upStart) bool { return s.running },
			append(action.Chain{p.alreadyRunning()}, connect...),
			action.Chain{
				branchUp("resume_paused", func(s upStart) bool { return s.paused },
					append(action.Chain{p.unpause()}, connect...), p.resumeSaved()),
			}),
	}
}

// prepareResume refuses a machine that was not suspended, and what could not be
// done once it goes on.
func (p *provider) prepareResume() action.Step {
	return head("prepare_resume", func(ctx context.Context, r *action.Run, next action.Next) error {
		s, state, err := p.openExisting(ctx, r)
		if err != nil || s == nil {
			return err
		}
		at := upStart{running: state == stateRunning, saved: state == stateSaved, paused: state == statePaused}
		if !at.running && !at.saved && !at.paused {
			return ErrNotSuspended.With("name", s.m.Name()).With("state", state)
		}
		upStartKey.Set(r, at)
		if err := p.Provisioning.Check(ctx, s.m, request(r)); err != nil {
			return err
		}
		if at.running {
			return next(ctx)
		}
		phases := int64(phasesSaved)
		if at.paused {
			phases = phasesPaused
		}
		return p.showProgress(ctx, s, fmt.Sprintf("Resuming machine '%s'", s.m.Name()), phases, next)
	})
}

// packageChain says why "package" does nothing, and what to do instead.
func (p *provider) packageChain() action.Chain {
	return action.Chain{head("package", func(context.Context, *action.Run, action.Next) error { return ErrPackage })}
}

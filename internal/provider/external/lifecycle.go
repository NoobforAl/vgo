// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package external

import (
	"context"
	"fmt"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// openExisting opens a session for a machine that is there, and returns its
// state. Without a machine it says so and returns no session.
func (p *provider) openExisting(ctx context.Context, r *action.Run) (*session, sdk.MachineState, error) {
	s, err := open(r)
	if err != nil {
		return nil, "", err
	}
	got, err := p.state(ctx)
	if err != nil {
		return nil, "", err
	}
	if got == sdk.NotCreated {
		s.m.UI().Info(notCreatedMessage)
		return nil, "", nil
	}
	return s, got, nil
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

// haltChain is Vagrant's action_halt.
func (p *provider) haltChain() action.Chain {
	return action.Chain{p.prepareExisting("prepare_halt"), p.halt()}
}

// halt has the plugin turn the machine off. How the guest shuts down is for the
// plugin: what it runs may be a computer that must not be switched off.
func (p *provider) halt() action.Step {
	return step("halt", func(ctx context.Context, r *action.Run, s *session) error {
		got, err := p.state(ctx)
		if err != nil || got == sdk.Stopped || got == sdk.NotCreated {
			return err
		}
		force, _ := core.ForceHaltKey.Get(r)
		switch {
		case got == sdk.Suspended:
			s.m.UI().Info("Discarding saved state of VM...")
		case force:
			s.m.UI().Info("Forcing shutdown of VM...")
		default:
			s.m.UI().Output("Attempting graceful shutdown of VM...")
		}
		err = p.do(ctx, "halt the machine",
			func(ctx context.Context, x Plugin, m *machine) error { return x.Halt(ctx, m, force) })
		if err != nil {
			return err
		}
		return p.mustBe(ctx, "halted", sdk.Stopped, sdk.NotCreated)
	})
}

// destroyChain is Vagrant's action_destroy. The command asks the user first.
func (p *provider) destroyChain() action.Chain {
	return action.Chain{
		p.prepareExisting("prepare_destroy"),
		step("destroy", func(ctx context.Context, _ *action.Run, s *session) error {
			return p.remove(ctx, s, s.m.ID())
		}),
	}
}

// reloadChain is Vagrant's action_reload: the machine is halted and started
// again with the configuration as it is now, which is checked first.
func (p *provider) reloadChain() action.Chain {
	return append(action.Chain{p.prepareReload(), p.halt(), p.checkOutdated()}, p.bootSteps()...)
}

// prepareReload refuses, while the machine still runs, what could not be done
// after it has been halted.
func (p *provider) prepareReload() action.Step {
	return head("prepare_reload", func(ctx context.Context, r *action.Run, next action.Next) error {
		s, _, err := p.openExisting(ctx, r)
		if err != nil || s == nil {
			return err
		}
		if err := p.checkConfiguration(ctx, s, request(r), true); err != nil {
			return err
		}
		p.warnIgnored(s.m)
		return p.showProgress(ctx, s, fmt.Sprintf("Reloading machine '%s'", s.m.Name()), phasesStart, next)
	})
}

// suspendChain is Vagrant's action_suspend.
func (p *provider) suspendChain() action.Chain {
	return action.Chain{
		p.prepareExisting("prepare_suspend"),
		step("suspend", func(ctx context.Context, _ *action.Run, s *session) error {
			got, err := p.state(ctx)
			if err != nil {
				return err
			}
			u := s.m.UI()
			switch got {
			case sdk.Running:
			case sdk.Suspended:
				u.Info("The VM is already suspended.")
				return nil
			default:
				u.Info(fmt.Sprintf("The VM is not running (its state is '%s'), so it was not suspended.", got))
				return nil
			}
			u.Info("Saving VM state and suspending execution...")
			err = p.do(ctx, "suspend the machine",
				func(ctx context.Context, x Plugin, m *machine) error { return x.Suspend(ctx, m) })
			if err != nil {
				return err
			}
			return p.mustBe(ctx, "suspended", sdk.Suspended)
		}),
	}
}

// resumeChain lets a suspended machine go on, and then runs the provisioners
// that are due.
func (p *provider) resumeChain() action.Chain {
	return action.Chain{p.prepareResume(), p.goOn()}
}

// prepareResume refuses a machine that was not suspended, and what could not be
// done once it goes on.
func (p *provider) prepareResume() action.Step {
	return head("prepare_resume", func(ctx context.Context, r *action.Run, next action.Next) error {
		s, found, err := p.openExisting(ctx, r)
		if err != nil || s == nil {
			return err
		}
		if found == sdk.Stopped {
			return ErrNotSuspended.With("name", s.m.Name()).With("state", found)
		}
		foundKey.Set(r, found)
		if err := p.checkConfiguration(ctx, s, request(r), false); err != nil {
			return err
		}
		if found == sdk.Running {
			return next(ctx)
		}
		return p.showProgress(ctx, s, fmt.Sprintf("Resuming machine '%s'", s.m.Name()), phasesStart, next)
	})
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"fmt"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
)

// ErrNotSuspended says that "resume" found nothing to go on with.
var ErrNotSuspended = apperr.New("vm_not_suspended",
	"The machine '%{name}' is not suspended: its state is '%{state}'. Run `vgo up`\n"+
		"to start it.")

// reloadChain is Vagrant's action_reload: the machine is halted and started
// again with the configuration as it is now, which is checked first.
func (p *provider) reloadChain() (action.Chain, bool) {
	chain := append(action.Chain{p.prepareReload()}, p.stopSteps()...)
	chain = append(chain, p.checkOutdated())
	return append(chain, p.bootChain()...), true
}

// prepareReload refuses, while the machine still runs, what could not be done
// after it has been halted.
func (p *provider) prepareReload() action.Step {
	return action.Step{ID: stepID("prepare_reload"), New: func() action.Middleware {
		return middleware(func(ctx context.Context, r *action.Run, next action.Next) error {
			s, _, err := p.openExisting(ctx, r)
			if err != nil || s == nil {
				return err
			}
			if err := p.checkConfiguration(ctx, s, request(r), upStart{}); err != nil {
				return err
			}
			title := fmt.Sprintf("Reloading machine '%s'", s.m.Name())
			return p.showProgress(ctx, s, title, phasesBoot, next)
		})
	}}
}

// suspendChain is Vagrant's action_suspend.
func (p *provider) suspendChain() (action.Chain, bool) {
	return action.Chain{p.prepareExisting("prepare_suspend"), p.suspend()}, true
}

// suspend saves the state of a running machine. It says so when there is
// nothing to save.
func (p *provider) suspend() action.Step {
	return step("suspend", func(ctx context.Context, _ *action.Run, s *session) error {
		state, err := s.current(ctx)
		if err != nil {
			return err
		}
		u := s.m.UI()
		switch {
		case state == stateRunning:
			u.Info("Saving VM state and suspending execution...")
			return s.d.Suspend(ctx, s.id())
		case is(state, stateSaved, stateAbortedSaved):
			u.Info("The VM is already suspended.")
		default:
			u.Info(fmt.Sprintf("The VM is not running (its state is '%s'), so it was not suspended.", state))
		}
		return nil
	})
}

// resumeChain is Vagrant's action_resume: a saved machine is started, a paused
// one goes on, and then the provisioners run that are due.
func (p *provider) resumeChain() (action.Chain, bool) {
	paused := append(action.Chain{p.unpause()}, p.connectRunning(), p.provision())
	return action.Chain{
		p.prepareResume(),
		branchUp("resume_running", func(s upStart) bool { return s.running },
			action.Chain{p.alreadyRunning(), p.connectRunning(), p.provision()},
			action.Chain{
				branchUp("resume_paused", func(s upStart) bool { return s.paused }, paused, p.resumeSaved()),
			}),
	}, true
}

// prepareResume refuses a machine that was not suspended, and what could not be
// done once it goes on.
func (p *provider) prepareResume() action.Step {
	return action.Step{ID: stepID("prepare_resume"), New: func() action.Middleware {
		return middleware(func(ctx context.Context, r *action.Run, next action.Next) error {
			s, state, err := p.openExisting(ctx, r)
			if err != nil || s == nil {
				return err
			}
			at := upStart{
				running: state == stateRunning,
				saved:   is(state, stateSaved, stateAbortedSaved),
				paused:  state == statePaused,
			}
			if !at.running && !at.saved && !at.paused {
				return ErrNotSuspended.With("name", s.m.Name()).With("state", state)
			}
			upStartKey.Set(r, at)
			req := request(r)
			if err := checkReachable(s.m, req, false); err != nil {
				return err
			}
			if err := p.Provisioning.Check(ctx, s.m, req); err != nil {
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
	}}
}

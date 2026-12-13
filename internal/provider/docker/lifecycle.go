// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package docker

import (
	"context"
	"fmt"
	"slices"

	"github.com/moby/moby/client"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

const notCreated = "The container hasn't been created yet."

// haltChain is Vagrant's action_halt.
func (p *provider) haltChain() action.Chain {
	return action.Chain{first("halt", func(ctx context.Context, r *action.Run, next action.Next) error {
		s, err := p.open(ctx, r)
		if err != nil {
			return err
		}
		if s.info, err = p.owned(ctx); err != nil {
			return err
		}
		force, _ := core.ForceHaltKey.Get(r)
		switch stateOf(s.info) {
		case string(core.StateNotCreated):
			s.m.UI().Info(notCreated)
		case stateStopped:
			s.m.UI().Info("The container is already stopped.")
		default:
			if err := p.stop(ctx, s, force); err != nil {
				return err
			}
		}
		return next(ctx)
	})}
}

// stop stops the container of the session. With force it is killed at once,
// else it has stop_timeout seconds to end.
func (p *provider) stop(ctx context.Context, s *session, force bool) error {
	id := s.info.ID
	if s.info.State.Paused {
		if _, err := s.api.ContainerUnpause(ctx, id, client.ContainerUnpauseOptions{}); err != nil {
			return fmt.Errorf("unpause the container: %w", err)
		}
	}
	timeout := s.m.Config().VM.Docker.StopTimeout.V
	if force {
		timeout = 0
	}
	s.m.UI().Info("Stopping container...")
	if _, err := s.api.ContainerStop(ctx, id, client.ContainerStopOptions{Timeout: &timeout}); err != nil {
		return fmt.Errorf("stop the container: %w", err)
	}
	return nil
}

// remove stops and deletes the container of the session, with the anonymous
// volumes it made.
func (p *provider) remove(ctx context.Context, s *session) error {
	if state := stateOf(s.info); state != stateStopped {
		if err := p.stop(ctx, s, false); err != nil {
			return err
		}
	}
	s.m.UI().Info("Deleting the container...")
	if _, err := s.api.ContainerRemove(ctx, s.info.ID,
		client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); err != nil {
		return fmt.Errorf("delete the container: %w", err)
	}
	return nil
}

// destroyChain is Vagrant's action_destroy. It removes the container vgo made,
// then the networks and the image only that container still needed.
func (p *provider) destroyChain() action.Chain {
	return action.Chain{first("destroy", func(ctx context.Context, r *action.Run, next action.Next) error {
		s, err := p.open(ctx, r)
		if err != nil {
			return err
		}
		if s.info, err = p.owned(ctx); err != nil {
			return err
		}
		u := s.m.UI()
		var networks []string
		if s.info == nil {
			u.Info(notCreated)
		} else {
			if s.info.NetworkSettings != nil {
				for _, n := range s.info.NetworkSettings.Networks {
					if n != nil && n.NetworkID != "" {
						networks = append(networks, n.NetworkID)
					}
				}
			}
			slices.Sort(networks)
			if err = p.remove(ctx, s); err != nil {
				return err
			}
		}
		// The container is gone: what cannot be cleaned up is only warned about.
		if err = p.removeNetworks(ctx, s.api, u, networks); err != nil {
			u.Warn(err.Error())
		}
		built, err := p.read(imageFile)
		if err != nil {
			return err
		}
		if err := p.removeImage(ctx, s.api, u, built); err != nil {
			u.Warn(err.Error())
		}
		if err := s.m.SetID(ctx, ""); err != nil {
			return err
		}
		return next(ctx)
	})}
}

// reloadChain is Vagrant's action_reload: the container is stopped and started
// again. One built from build_dir is built and made anew.
func (p *provider) reloadChain() action.Chain {
	chain := action.Chain{p.prepareUp("Reloading machine '%s'", true), p.stopForReload()}
	return append(chain, p.startSteps()...)
}

// stopForReload ends the chain when there is no container.
func (p *provider) stopForReload() action.Step {
	return around("stop", func(ctx context.Context, _ *action.Run, s *session, next action.Next) (err error) {
		if s.info, err = p.owned(ctx); err != nil {
			return err
		}
		if s.info == nil {
			s.m.UI().Info(notCreated)
			return nil
		}
		s.reload = true
		if stateOf(s.info) != stateStopped {
			if err := p.stop(ctx, s, false); err != nil {
				return err
			}
		}
		return next(ctx)
	})
}

// provisionChain is Vagrant's action_provision.
func (p *provider) provisionChain() action.Chain {
	return action.Chain{p.prepareProvision(), p.waitForCommunicator(), p.provision()}
}

// prepareProvision ends the chain unless the container runs and has SSH. Asked
// for by name, provisioners run although the machine has been provisioned.
func (p *provider) prepareProvision() action.Step {
	return first("prepare_provision", func(ctx context.Context, r *action.Run, next action.Next) error {
		s, err := p.open(ctx, r)
		if err != nil {
			return err
		}
		if s.info, err = p.owned(ctx); err != nil {
			return err
		}
		switch {
		case s.info == nil:
			s.m.UI().Info(notCreated)
			return nil
		case stateOf(s.info) != stateRunning:
			s.m.UI().Info("The container is not currently running.")
			return nil
		}
		req := request(r)
		if req.Mode == core.ProvisionAuto {
			req.Mode = core.ProvisionForced
			core.ProvisionKey.Set(r, req)
		}
		if p.usesSSH() {
			if err := p.Provisioning.Check(ctx, s.m, req); err != nil {
				return fmt.Errorf("check the provisioners: %w", err)
			}
		}
		s.wasRunning = true
		return next(ctx)
	})
}

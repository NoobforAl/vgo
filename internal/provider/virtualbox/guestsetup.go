// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

const notRunningMessage = "VM is not currently running. Please, first bring it up with `vgo up`\n" +
	"then run this command."

// hasFolders reports whether the machine has a folder to set up in the guest.
func hasFolders(cfg *config.Config) bool {
	return slices.ContainsFunc(cfg.VM.SyncedFolders, func(f *config.SyncedFolder) bool { return !f.Disabled.V })
}

// request is what the user asked about provisioning.
func request(r *action.Run) core.ProvisionRequest {
	req, _ := core.ProvisionKey.Get(r)
	return req
}

// needGuest returns the system in the machine, or says why it is not known.
func (s *session) needGuest(what string) (core.Guest, error) {
	if s.guest == nil {
		return nil, ErrGuestUnknown.With("what", what).Wrap(s.guestErr)
	}
	return s.guest, nil
}

// inGuest is a step that works in the running machine. An interrupt ends it.
func inGuest(name string, work func(ctx context.Context, r *action.Run, s *session) error) action.Step {
	return step(name, func(ctx context.Context, r *action.Run, s *session) error {
		if interrupted(ctx) {
			return action.ErrInterrupted
		}
		wait, cancel := interruptible(ctx)
		defer cancel()
		return orInterrupted(ctx, work(wait, r, s))
	})
}

// setHostname is Vagrant's SetHostname.
func (p *provider) setHostname() action.Step {
	return inGuest("set_hostname", func(ctx context.Context, _ *action.Run, s *session) error {
		vm := &s.m.Config().VM
		name, ok := vm.Hostname.Get()
		if !ok || name == "" || !vm.AllowHostsModification.V {
			return nil
		}
		guest, err := s.needGuest("set the hostname")
		if err != nil {
			return err
		}
		setter, ok := guest.(core.HostnameSetter)
		if !ok {
			return ErrGuestCapability.With("guest", guest.Name()).With("what", "setting the hostname")
		}
		s.task.Describe("Setting the hostname")
		s.m.UI().Info("Setting hostname...")
		if err := setter.SetHostname(ctx, s.comm, name); err != nil {
			return fmt.Errorf("set the hostname: %w", err)
		}
		return nil
	})
}

// configureNetworks brings up the interfaces of the private and public networks,
// which needs the machine to run.
func (p *provider) configureNetworks() action.Step {
	return inGuest("configure_networks", func(ctx context.Context, _ *action.Run, s *session) error {
		if !slices.ContainsFunc(s.nics, func(n nic) bool { return n.configure && n.autoConfig }) {
			return nil
		}
		guest, err := s.needGuest("configure the networks")
		if err != nil {
			return err
		}
		configurer, ok := guest.(core.NetworkConfigurer)
		if !ok {
			return ErrGuestCapability.With("guest", guest.Name()).With("what", "configuring networks")
		}
		info, err := s.d.Info(ctx, s.id())
		if err != nil {
			return err
		}
		networks, err := guestNetworks(info, s.nics)
		if err != nil {
			return err
		}
		s.task.Describe("Configuring the networks")
		s.m.UI().Info("Configuring and enabling network interfaces...")
		if err := configurer.ConfigureNetworks(ctx, s.comm, networks); err != nil {
			return fmt.Errorf("configure the networks: %w", err)
		}
		return nil
	})
}

func (p *provider) enableFolders() action.Step {
	return inGuest("enable_synced_folders", func(ctx context.Context, _ *action.Run, s *session) error {
		if !hasFolders(s.m.Config()) {
			return nil
		}
		s.task.Describe("Setting up the synced folders")
		return p.enable(ctx, s)
	})
}

// enable sets the synced folders up in the guest. It runs again after a
// provisioner has rebooted the machine.
func (p *provider) enable(ctx context.Context, s *session) error {
	guest, err := s.needGuest("set up the synced folders")
	if err != nil {
		return err
	}
	info, err := p.SSHInfo(ctx)
	if err != nil {
		return err
	}
	if err := p.Folders.Enable(ctx, core.FolderTarget{
		Machine: s.m, Communicator: s.comm, Guest: guest, SSH: info,
	}); err != nil {
		return fmt.Errorf("set up the synced folders: %w", err)
	}
	return nil
}

// provision runs the provisioners. It does nothing when the step before it did
// not connect to the machine.
func (p *provider) provision() action.Step {
	return inGuest("provision", func(ctx context.Context, r *action.Run, s *session) error {
		if s.comm == nil {
			return nil
		}
		req := request(r)
		if req.Mode != core.ProvisionDisabled && len(s.m.Config().VM.Provisioners) > 0 {
			if _, err := s.needGuest("run the provisioners"); err != nil {
				return err
			}
		}
		s.task.Describe("Provisioning")
		err := p.Provisioning.Run(ctx, core.ProvisionTarget{
			Machine: s.m, Communicator: s.comm, Guest: s.guest,
			AfterReboot: func(ctx context.Context) error {
				if !hasFolders(s.m.Config()) {
					return nil
				}
				return p.enable(ctx, s)
			},
		}, req)
		if err != nil {
			return fmt.Errorf("provision the machine: %w", err)
		}
		return nil
	})
}

// connectRunning connects to a machine that runs already, when there is a
// provisioner that may have to run in it.
func (p *provider) connectRunning() action.Step {
	return around("connect", func(ctx context.Context, r *action.Run, s *session, next action.Next) error {
		cfg := s.m.Config()
		if request(r).Mode == core.ProvisionDisabled || len(cfg.VM.Provisioners) == 0 {
			return next(ctx)
		}
		c, err := p.Connect(s.m, p.SSHInfo)
		if err != nil {
			return fmt.Errorf("set up the connection to the machine: %w", err)
		}
		defer closeComm(s, c)
		timeout := time.Duration(cfg.VM.BootTimeout.V) * time.Second
		if err = p.awaitReady(ctx, c, timeout, []string{stateRunning}); err != nil {
			return err
		}
		guest, err := p.DetectGuest(ctx, c, cfg.VM.Guest.V)
		if err != nil {
			return orInterrupted(ctx, fmt.Errorf("detect the guest system: %w", err))
		}
		s.comm, s.guest = c, guest
		return next(ctx)
	})
}

func closeComm(s *session, c core.Communicator) {
	if err := c.Close(); err != nil {
		s.m.UI().Detail("Closing the connection to the machine: " + err.Error())
	}
}

// provisionChain is Vagrant's action_provision.
func (p *provider) provisionChain() action.Chain {
	return action.Chain{p.prepareProvision(), p.connectRunning(), p.provision()}
}

// prepareProvision ends the chain unless the machine runs. Asked for by name,
// provisioners run although the machine has been provisioned before.
func (p *provider) prepareProvision() action.Step {
	return action.Step{ID: stepID("prepare_provision"), New: func() action.Middleware {
		return middleware(func(ctx context.Context, r *action.Run, next action.Next) error {
			s, err := p.open(ctx, r)
			if err != nil {
				return err
			}
			state, err := p.State(ctx)
			if err != nil {
				return err
			}
			switch {
			case state.ID == core.StateNotCreated:
				s.m.UI().Info(notCreatedMessage)
				return nil
			case string(state.ID) == stateInaccessible:
				return ErrInaccessible
			case string(state.ID) != stateRunning:
				s.m.UI().Info(notRunningMessage)
				return nil
			}
			req := request(r)
			if req.Mode == core.ProvisionAuto {
				req.Mode = core.ProvisionForced
				core.ProvisionKey.Set(r, req)
			}
			if err := p.Provisioning.Check(s.m, req); err != nil {
				return err
			}
			return next(ctx)
		})
	}}
}

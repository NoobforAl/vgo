// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
	"github.com/NoobforAl/vgo/internal/ui"
)

// appliance is the file of a VirtualBox box that describes the machine.
const appliance = "box.ovf"

// The phases of "up", which its progress counts.
const (
	phasesCreate = 6 // box, disk space, import, configure, boot, wait
	phasesBoot   = 3 // configure, boot, wait
	phasesSaved  = 2 // boot, wait
	phasesPaused = 1
)

// upStart is how "up" finds the machine.
type upStart struct {
	create, running, saved, paused bool
}

var upStartKey = action.NewKey[upStart]()

func started(r *action.Run) upStart {
	s, _ := upStartKey.Get(r)
	return s
}

// upChain is Vagrant's action_up, with action_start and action_boot written
// out. What "up" does depends on the state it finds the machine in. The steps
// that follow the boot are those Vagrant runs on the way back out of its chain.
func (p *provider) upChain() action.Chain {
	create := action.Chain{
		p.handleBox(),
		p.checkDiskSpace(),
		p.checkResources(),
		p.customize("pre-import"),
		p.importBox(),
		p.matchMAC(),
	}
	return action.Chain{
		p.prepareUp(),
		branchUp("create_if_new", func(s upStart) bool { return s.create }, create, nil),
		p.checkOutdated(),
		branchUp("start", func(s upStart) bool { return s.running },
			action.Chain{p.alreadyRunning(), p.connectRunning(), p.provision()}, p.startStopped()),
	}
}

// startStopped starts a machine that does not run, as the state it was found in
// asks for.
func (p *provider) startStopped() action.Chain {
	return action.Chain{
		branchUp("start_saved", func(s upStart) bool { return s.saved }, p.resumeSaved(), action.Chain{
			branchUp("start_paused", func(s upStart) bool { return s.paused },
				action.Chain{p.unpause()}, p.bootChain()),
		}),
	}
}

// bootChain is Vagrant's action_boot: it sets a machine that is off up and
// starts it.
func (p *provider) bootChain() action.Chain {
	return action.Chain{
		p.checkResources(),
		p.setName(),
		p.clearForwardedPorts(),
		p.checkPorts(true),
		p.cloudInitSetup(),
		p.configureStorage(),
		p.prepareFolders(),
		p.network(),
		p.forwardPorts(),
		p.saneDefaults(),
		p.customize("pre-boot"),
		p.applySize(),
		p.boot("Booting VM..."),
		p.customize("post-boot"),
		p.waitForMachine(stateStarting, stateRunning, statePaused),
		p.customize("post-comm"),
		inReachable("cloud_init", p.cloudInitWait()),
		p.checkGuestAdditions(),
		p.setHostname(),
		p.configureNetworks(),
		p.enableFolders(),
		p.provision(),
	}
}

// resumeSaved starts a machine from its saved state.
func (p *provider) resumeSaved() action.Chain {
	return action.Chain{
		p.checkResources(),
		p.checkPorts(false),
		p.boot("Resuming suspended VM..."),
		p.waitForMachine(stateRestoring, stateRunning),
		p.provision(),
	}
}

// branchUp branches on how the machine was found.
func branchUp(name string, cond func(upStart) bool, then, otherwise action.Chain) action.Step {
	return branchOn(name, func(r *action.Run) bool { return cond(started(r)) }, then, otherwise)
}

func branchOn(name string, cond func(*action.Run) bool, then, otherwise action.Chain) action.Step {
	return action.Step{ID: stepID(name), New: func() action.Middleware {
		return &action.Branch{Cond: cond, Then: then, Else: otherwise}
	}}
}

// prepareUp looks at the machine, refuses what cannot be done before anything
// is created, and shows the progress of the whole action.
func (p *provider) prepareUp() action.Step {
	return action.Step{ID: stepID("prepare_up"), New: func() action.Middleware {
		return middleware(func(ctx context.Context, r *action.Run, next action.Next) error {
			s, err := p.open(ctx, r)
			if err != nil {
				return err
			}
			state, err := p.State(ctx)
			if err != nil {
				return err
			}
			id := string(state.ID)
			at := upStart{
				create:  state.ID == core.StateNotCreated,
				running: id == stateRunning,
				saved:   is(id, stateSaved, stateAbortedSaved),
				paused:  id == statePaused,
			}
			upStartKey.Set(r, at)
			if id == stateInaccessible {
				return ErrInaccessible
			}

			if err = p.checkConfiguration(ctx, s, request(r), at); err != nil {
				return err
			}

			phases := int64(phasesBoot)
			switch {
			case at.running:
				return next(ctx)
			case at.create:
				phases = phasesCreate
			case at.saved:
				phases = phasesSaved
			case at.paused:
				phases = phasesPaused
			}
			return p.showProgress(ctx, s, fmt.Sprintf("Bringing machine '%s' up", s.m.Name()), phases, next)
		})
	}}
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

// checkConfiguration refuses what cannot be carried out, for what is going to be
// done with the machine. "reload" and "snapshot restore" ask before they turn a
// running machine off, as one that is going to boot.
func (p *provider) checkConfiguration(ctx context.Context, s *session, req core.ProvisionRequest, at upStart) error {
	cfg := s.m.Config()
	if err := p.checkSupported(cfg, s.d.Version()); err != nil {
		return err
	}
	// A paused machine only goes on; nothing is set up in it.
	if at.paused {
		return nil
	}
	// The machine is set up when it boots.
	boots := !at.running && !at.saved
	if err := checkReachable(s.m, req, boots); err != nil {
		return err
	}
	if err := p.Provisioning.Check(ctx, s.m, req); err != nil {
		return err
	}
	if !boots {
		return nil
	}
	if _, err := compileForwards(cfg); err != nil {
		return err
	}
	// No folder is set up in a machine that cannot be reached.
	if noCommunicator(cfg) {
		return nil
	}
	return p.Folders.Check(s.m)
}

// prepareFolders is what the synced folders need while the machine is off.
func (p *provider) prepareFolders() action.Step {
	return step("synced_folders", func(ctx context.Context, _ *action.Run, s *session) error {
		if noCommunicator(s.m.Config()) {
			return p.leaveFoldersOut(ctx, s)
		}
		if err := p.Folders.Prepare(ctx, s.m, p); err != nil {
			return orInterrupted(ctx, fmt.Errorf("prepare the synced folders: %w", err))
		}
		return nil
	})
}

func (p *provider) alreadyRunning() action.Step {
	return step("already_running", func(_ context.Context, _ *action.Run, s *session) error {
		s.m.UI().Output("VM is already running.")
		return nil
	})
}

func (p *provider) unpause() action.Step {
	return step("unpause", func(ctx context.Context, _ *action.Run, s *session) error {
		s.phase("Unpausing")
		s.m.UI().Info("Unpausing the VM...")
		return s.d.Resume(ctx, s.id())
	})
}

// importStep makes the machine from the box, and takes it away again when "up"
// does not reach its end. A machine that has started and then fails with a
// reported error, such as a boot timeout, is kept to be looked at, and so is one
// that answered and then failed in any way but an interrupt, such as in a
// provisioner. One that never started is removed, or the next "up" would use it
// without the settings it did not get.
//
// Vagrant keeps both of the latter.
type importStep struct {
	p *provider
	s *session // set by Call, for Recover
}

func (p *provider) importBox() action.Step {
	return action.Step{ID: stepID("import"), New: func() action.Middleware { return &importStep{p: p} }}
}

// Call implements action.Middleware.
func (i *importStep) Call(ctx context.Context, r *action.Run, next action.Next) error {
	s, ok := sessionKey.Get(r)
	if !ok || s.box == nil {
		return errNoSession
	}
	i.s = s
	s.phase("Importing the box")
	create, missing := i.p.importAppliance, ErrImportFailure
	if s.linkedClone() {
		create, missing = i.p.clone, ErrCloneFailure
	}
	if err := create(ctx, s); err != nil {
		return err
	}
	uuid, err := findVM(ctx, s.d, s.importing)
	if err != nil {
		return err
	}
	if uuid == "" {
		return missing.With("name", s.importing)
	}
	s.created = uuid
	if err = s.m.SetID(ctx, uuid); err != nil {
		return err
	}
	meta, err := json.Marshal(core.BoxMeta{
		Name: s.box.Name, Version: s.box.Version, Provider: s.box.Provider, Architecture: s.box.Architecture,
	})
	if err != nil {
		return fmt.Errorf("record the box of the machine: %w", err)
	}
	if err := s.m.Data().WriteFile(core.BoxMetaFile, meta); err != nil {
		return fmt.Errorf("record the box of the machine: %w", err)
	}
	return next(ctx)
}

// importAppliance makes the machine s.importing from the files of the box.
func (p *provider) importAppliance(ctx context.Context, s *session) error {
	s.m.UI().Info(fmt.Sprintf("Importing base box '%s'...", s.box.Name))
	ovf := filepath.Join(s.box.Dir, appliance)
	plan, err := s.d.PlanImport(ctx, ovf)
	if err != nil {
		return err
	}
	s.importing = p.uniqueName(plan.SuggestedName)
	return s.d.Import(ctx, ovf, s.importing, plan, func(percent int) {
		s.task.Describe(fmt.Sprintf("Importing the box (%d%%)", percent))
	})
}

// Recover implements action.Recoverer.
func (i *importStep) Recover(ctx context.Context, r *action.Run, cause error) {
	s := i.s
	if s == nil || s.importing == "" {
		return
	}
	u := s.m.UI()
	uuid := s.created
	if uuid == "" {
		// The import stopped half way: the name, which no other machine has,
		// says whether it left one behind.
		var err error
		if uuid, err = findVM(ctx, s.d, s.importing); err != nil {
			u.Error(fmt.Sprintf("vgo could not check for a partly imported machine named '%s': %v", s.importing, err))
			return
		}
		if uuid == "" {
			return
		}
	}
	if keepOnError(r) || (s.started && reported(cause)) || (s.ready && !abandoned(cause)) {
		if s.created == "" {
			if err := s.m.SetID(ctx, uuid); err != nil {
				u.Error(err.Error())
			}
		}
		u.Warn("The machine is kept. \"vgo destroy\" removes it.")
		return
	}
	if err := i.p.remove(ctx, s, uuid); err != nil {
		u.Error(fmt.Sprintf("vgo could not remove the machine it created (ID %s): %v\n"+
			"\"vgo destroy\" tries again.", uuid, err))
	}
}

// remove turns off and deletes a machine, and forgets it.
func (p *provider) remove(ctx context.Context, s *session, uuid string) error {
	if err := checkNoClones(ctx, s.d, uuid); err != nil {
		return err
	}
	if err := core.CleanFolders(ctx, p.Folders, s.m); err != nil {
		return err
	}
	s.m.UI().Info("Destroying VM and associated drives...")
	info, err := s.d.Info(ctx, uuid)
	switch {
	case errors.Is(err, driver.ErrVMNotFound):
		return s.m.SetID(ctx, "")
	case err != nil:
		return err
	}
	if is(info.State, stateRunning, statePaused, stateStarting, stateGuru, "stuck") {
		if err := s.d.PowerOff(ctx, uuid); err != nil {
			return err
		}
		// VirtualBox keeps the machine locked for a moment.
		if err := p.host.wait(ctx, p.host.poll); err != nil {
			return err
		}
	}
	if err := s.d.Delete(ctx, uuid); err != nil && !errors.Is(err, driver.ErrVMNotFound) {
		return err
	}
	return s.m.SetID(ctx, "")
}

// findVM returns the ID of the machine with the name, or "".
func findVM(ctx context.Context, d *driver.Driver, name string) (string, error) {
	vms, err := d.ListVMs(ctx)
	if err != nil {
		return "", err
	}
	for _, vm := range vms {
		if vm.Name == name {
			return vm.UUID, nil
		}
	}
	return "", nil
}

func (p *provider) matchMAC() action.Step {
	return step("match_mac", func(ctx context.Context, _ *action.Run, s *session) error {
		mac, ok := s.m.Config().VM.BaseMAC.Get()
		if ok && mac != "" {
			s.m.UI().Info("Matching MAC address for NAT networking...")
		} else {
			s.m.UI().Info("Generating MAC address for NAT networking...")
			mac = "auto"
		}
		return s.d.Modify(ctx, s.id(), "--macaddress1", mac)
	})
}

// fileExists reports whether path is a regular file.
func fileExists(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return info.Mode().IsRegular()
}

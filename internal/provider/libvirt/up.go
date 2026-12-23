// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package libvirt

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui"
)

// The phases of "up", which its progress counts.
const (
	phasesCreate = 5 // box, disk space, create, boot, wait
	phasesBoot   = 3 // configure, boot, wait
	phasesSaved  = 2 // boot, wait
	phasesPaused = 1
)

// upStart is how "up" finds the machine.
type upStart struct {
	create, running, saved, paused bool
}

var upStartKey = action.NewKey[upStart]()

func branchUp(name string, cond func(upStart) bool, then, otherwise action.Chain) action.Step {
	return branchOn(name, func(r *action.Run) bool {
		s, _ := upStartKey.Get(r)
		return cond(s)
	}, then, otherwise)
}

// upChain is Vagrant's action_up, with action_start written out.
func (p *provider) upChain() action.Chain {
	create := append(action.Chain{
		p.handleBox(),
		p.checkDiskSpace(),
		p.checkResources(),
		p.create(),
		p.checkOutdated(),
	}, p.runChain()...)
	return action.Chain{
		p.prepareUp(),
		branchUp("create_if_new", func(s upStart) bool { return s.create }, create, action.Chain{
			p.checkOutdated(),
			branchUp("start", func(s upStart) bool { return s.running },
				action.Chain{p.alreadyRunning(), p.connectRunning(), p.provision()}, p.startStopped()),
		}),
	}
}

// startStopped starts a machine that does not run, as the state it was found in
// asks for.
func (p *provider) startStopped() action.Chain {
	return action.Chain{
		branchUp("start_saved", func(s upStart) bool { return s.saved }, p.resumeSaved(), action.Chain{
			branchUp("start_paused", func(s upStart) bool { return s.paused },
				action.Chain{p.unpause(), p.connectRunning(), p.provision()}, p.bootChain()),
		}),
	}
}

// bootChain sets a machine that is off up and starts it.
func (p *provider) bootChain() action.Chain {
	return append(action.Chain{p.checkResources(), p.configure()}, p.runChain()...)
}

// runChain starts a machine that is set up.
func (p *provider) runChain() action.Chain {
	return action.Chain{
		p.prepareFolders(),
		p.boot("Booting VM..."),
		p.waitForMachine(),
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
		p.boot("Resuming suspended VM..."),
		p.waitForMachine(),
		p.provision(),
	}
}

// prepareUp looks at the machine, refuses what cannot be done before anything
// is created, and shows the progress of the whole action.
func (p *provider) prepareUp() action.Step {
	return head("prepare_up", func(ctx context.Context, r *action.Run, next action.Next) error {
		s, err := open(r)
		if err != nil {
			return err
		}
		state, err := p.status(ctx)
		if err != nil {
			return err
		}
		at := upStart{
			create:  state == string(core.StateNotCreated),
			running: state == stateRunning,
			saved:   state == stateSaved,
			paused:  state == statePaused,
		}
		if !at.create {
			if !at.running && !at.saved && !at.paused && state != stateShutoff {
				return ErrBusy.With("state", state)
			}
			if err = p.openRecord(ctx, s); err != nil {
				return err
			}
		}
		upStartKey.Set(r, at)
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
}

// openRecord reads the record of a machine that is there and refuses to work on
// one vgo did not make.
func (p *provider) openRecord(ctx context.Context, s *session) error {
	rec, err := p.existing()
	if err != nil {
		return err
	}
	v, err := p.virsh(rec.URI)
	if err != nil {
		return err
	}
	return p.locked(ctx, func(home string) error {
		if err := v.owned(ctx, home, rec.UUID); err != nil {
			return err
		}
		s.rec = rec
		return nil
	})
}

// owned refuses a machine that does not carry the mark of this home.
func (v virsh) owned(ctx context.Context, home, uuid string) error {
	d, err := v.domain(ctx, uuid)
	if err != nil {
		return err
	}
	if d.UUID != uuid || !d.Metadata.marked(home, uuid) {
		return ErrNotOurs.With("what", "machine").With("name", d.Name)
	}
	return nil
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
	if err := checkSupported(cfg); err != nil {
		return err
	}
	if err := p.Provisioning.Check(ctx, s.m, req); err != nil {
		return err
	}
	// The machine is set up when it boots; a paused one only goes on.
	if at.running || at.saved || at.paused {
		return nil
	}
	if err := p.checkFolders(s.m); err != nil {
		return err
	}
	if _, err := compileNetworks(cfg); err != nil {
		return err
	}
	l := cfg.VM.Libvirt
	uri := l.URI.V
	if !at.create {
		uri = s.rec.URI
		if s.rec.URI != l.URI.V || s.rec.Pool != l.StoragePool.V {
			s.m.UI().Warn(fmt.Sprintf("libvirt.uri and libvirt.storage_pool_name only count when a machine is made.\n"+
				"This one stays at %s, in the pool '%s'.", s.rec.URI, s.rec.Pool))
		}
	}
	v, err := p.virsh(uri)
	if err != nil {
		return err
	}
	if at.create {
		if err = v.reachable(ctx); err != nil {
			return err
		}
		if _, err = v.pool(ctx, l.StoragePool.V); err != nil {
			return err
		}
	}
	if l.Driver.V != driverKVM {
		return nil
	}
	res, err := v.try(ctx, nil, "domcapabilities", arg("virttype", driverKVM), arg("arch", machineArch))
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return ErrNoKVM.With("message", said(res))
	}
	return nil
}

var notInName = regexp.MustCompile(`(?i)[^-a-z0-9_]`)

// longestPrefix keeps the name of a machine readable.
const longestPrefix = 70

// newName is the name of a machine: the project, the machine and the start of its
// UUID, which makes it differ from every other.
func newName(m core.MachineContext, uuid string) string {
	prefix := notInName.ReplaceAllString(filepath.Base(m.ProjectDir())+"_"+m.Name(), "")
	if len(prefix) > longestPrefix {
		prefix = prefix[:longestPrefix]
	}
	return "vgo_" + prefix + "_" + uuid[:8]
}

// boot starts the machine, which also resumes a saved one.
func (p *provider) boot(message string) action.Step {
	return step("boot", func(ctx context.Context, _ *action.Run, s *session) error {
		s.phase("Booting")
		s.m.UI().Info(message)
		v, err := p.virsh(s.rec.URI)
		if err != nil {
			return err
		}
		if err := p.activate(ctx, v, s.rec.UUID); err != nil {
			return err
		}
		if err := v.power(ctx, powerStart, s.rec.UUID); err != nil {
			return fmt.Errorf("start the machine: %w", err)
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
		if err = p.awaitReady(ctx, c, timeout, []string{stateRunning}); err != nil {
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

// awaitReady waits for the communicator, and gives up when the time is over,
// the machine leaves the states or the run is interrupted.
func (p *provider) awaitReady(ctx context.Context, c core.Communicator, timeout time.Duration, states []string) error {
	base, cancelBase := interruptible(ctx)
	defer cancelBase()
	wait, cancel := context.WithCancel(base)
	if timeout > 0 {
		wait, cancel = context.WithTimeout(base, timeout)
	}
	defer cancel()

	var (
		watcher sync.WaitGroup
		bad     string
	)
	watcher.Go(func() {
		for p.host.wait(wait, p.host.poll) == nil {
			got, err := p.status(wait)
			// A question libvirt cannot answer just now is asked again.
			if err == nil && !slices.Contains(states, got) {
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
		return ErrBootBadState.With("valid", strings.Join(states, ", ")).With("invalid", bad)
	case err == nil:
		return nil
	case expired:
		return ErrBootTimeout.With("hint", p.timeoutHint(ctx)).Wrap(err)
	}
	return fmt.Errorf("wait for the machine: %w", err)
}

// timeoutHint says what is known of a machine that did not answer in time.
func (p *provider) timeoutHint(ctx context.Context) string {
	hint := ""
	if p.m.Config().SSH.Host.Or("") == "" {
		if address, err := p.address(ctx); err == nil && address == "" {
			hint = "\n\nThe machine never asked for an address with DHCP. \"virsh console\" may show why."
		}
	}
	if p.m.Config().VM.Libvirt.Driver.V != driverKVM {
		hint += "\n\nThe machine is emulated (libvirt.driver \"qemu\"), which is slow: set\n" +
			"config.vm.boot_timeout to more seconds."
	}
	return hint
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
		return p.power(ctx, s, powerResume)
	})
}

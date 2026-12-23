// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package hyperv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui"
)

// The phases of "up", which its progress counts.
const (
	phasesCreate = 7 // box, disk space, import, configure, boot, address, wait
	phasesBoot   = 4 // configure, boot, address, wait
	phasesSaved  = 3 // boot, address, wait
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
	create := action.Chain{
		p.handleBox(),
		p.checkDiskSpace(),
		p.checkResources(),
		p.checkAccess(),
		p.importBox(),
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
				action.Chain{p.unpause(), p.connectRunning(), p.provision()}, p.bootChain()),
		}),
	}
}

// bootChain sets a machine that is off up and starts it.
func (p *provider) bootChain() action.Chain {
	return action.Chain{
		p.checkResources(),
		p.configure(),
		p.prepareFolders(),
		p.boot("Booting VM..."),
		p.waitForAddress(),
		p.waitForMachine(),
		p.setHostname(),
		p.enableFolders(),
		p.provision(),
	}
}

// resumeSaved starts a machine from its saved state.
func (p *provider) resumeSaved() action.Chain {
	return action.Chain{
		p.checkResources(),
		p.boot("Resuming suspended VM..."),
		p.waitForAddress(),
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
		got, err := p.status(ctx, false)
		if err != nil {
			return err
		}
		at := upStart{
			create:  got.State == string(core.StateNotCreated),
			running: got.State == stateRunning,
			saved:   got.State == stateSaved,
			paused:  got.State == statePaused,
		}
		if !at.create && !at.running && !at.saved && !at.paused && got.State != stateOff {
			return ErrBusy.With("state", got.State)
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
	if err := checkSupported(s.m.Config()); err != nil {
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
	return p.chooseSwitch(ctx, s, at.create)
}

var notInName = regexp.MustCompile(`(?i)[^-a-z0-9_]`)

// longestPrefix keeps the name vgo makes within what Hyper-V takes.
const longestPrefix = 70

// newName is the name of a machine nobody named: the project, the machine, the
// time and a random number, as Vagrant makes it.
func (p *provider) newName(m core.MachineContext) string {
	prefix := notInName.ReplaceAllString(filepath.Base(m.ProjectDir())+"_"+m.Name(), "")
	if len(prefix) > longestPrefix {
		prefix = prefix[:longestPrefix]
	}
	return fmt.Sprintf("%s_%d_%d", prefix, p.host.now().UnixMilli(), p.host.random())
}

// The IDs of the integration services Vagrant knows by name, which are the same
// in every language of Windows.
var integrationServiceIDs = map[string]string{
	"guest_service_interface": "6C09BB55-D683-4DA0-8931-C9BF705F6480",
	"heartbeat":               "84EAAE65-2F2E-45F5-9BB5-0E857DC8EB47",
	"key_value_pair_exchange": "2A34B1C2-FD73-4043-8A5B-DD2159BC743F",
	"shutdown":                "9F8233AC-BE49-4C79-8EE3-E7E1985B2077",
	"time_synchronization":    "2497F4DE-E9FA-4204-80E4-4B75C46419C0",
	"vss":                     "5CED1297-4598-4915-A5FC-AD21BB4D02A4",
}

type serviceInput struct {
	Name   string `json:"name"`
	ID     string `json:"id"`
	Enable bool   `json:"enable"`
}

type configureInput struct {
	VM                       string         `json:"vm"`
	Name                     string         `json:"name"`
	Switch                   string         `json:"switch"`
	Memory                   int            `json:"memory"`
	MaxMemory                int            `json:"maxMemory"`
	Processors               int            `json:"processors"`
	AutoStartAction          string         `json:"autoStartAction"`
	AutoStopAction           string         `json:"autoStopAction"`
	Checkpoints              bool           `json:"checkpoints"`
	AutomaticCheckpoints     bool           `json:"automaticCheckpoints"`
	VirtualizationExtensions bool           `json:"virtualizationExtensions"`
	VLAN                     int            `json:"vlan"`
	MAC                      string         `json:"mac"`
	Services                 []serviceInput `json:"services"`
	EnhancedSession          bool           `json:"enhancedSession"`
}

// configure gives a machine that is off what the configuration says, and
// connects it to its switch.
func (p *provider) configure() action.Step {
	return step("configure", func(ctx context.Context, _ *action.Run, s *session) error {
		s.phase("Configuring")
		warnIgnored(s.m)
		h := s.m.Config().VM.HyperV
		in := configureInput{
			VM: s.m.ID(), Name: h.VMName.V, Switch: s.toSwitch.ID,
			Memory: h.Memory.V, MaxMemory: h.MaxMemory.V, Processors: h.CPUs.V,
			AutoStartAction: h.AutoStartAction.V, AutoStopAction: h.AutoStopAction.V,
			Checkpoints: h.EnableCheckpoints.V, AutomaticCheckpoints: h.EnableAutomaticCheckpoints.V,
			VirtualizationExtensions: h.EnableVirtualizationExtensions.V,
			VLAN:                     h.VLANID.V, EnhancedSession: h.EnableEnhancedSessionMode.V,
			Services: []serviceInput{},
		}
		if s.smaller != nil {
			in.Memory, in.Processors = s.smaller.MemoryMB, s.smaller.CPUs
		}
		if h.MAC.V != "" {
			mac, ok := config.NormalMAC(h.MAC.V)
			if !ok {
				return ErrUnsupported.With("settings", "- hyperv.mac is not six bytes in hex"+place(h.MAC.Pos))
			}
			in.MAC = mac
		}
		for _, service := range h.IntegrationServices {
			in.Services = append(in.Services, serviceInput{
				Name: service.Name, ID: integrationServiceIDs[service.Name], Enable: service.Enable,
			})
		}
		if in.Name == "" {
			_, err := s.m.Data().ReadFile(setNameFile)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				in.Name = p.newName(s.m)
			case err != nil:
				return fmt.Errorf("read whether the machine is named: %w", err)
			}
		}

		u := s.m.UI()
		u.Info("Configuring the VM...")
		if in.Name != "" {
			u.Detail("Name: " + in.Name)
		}
		if s.toSwitch.ID != "" {
			u.Detail("Virtual switch: " + s.toSwitch.Name)
		}
		if err := p.call(ctx, scriptConfigure, in, nil); err != nil {
			return fmt.Errorf("configure the machine: %w", err)
		}
		stamp := []byte(strconv.FormatInt(p.host.now().Unix(), 10))
		for _, file := range []string{setNameFile, configuredFile} {
			if err := s.m.Data().WriteFile(file, stamp); err != nil {
				return fmt.Errorf("remember that the machine is set up: %w", err)
			}
		}
		return nil
	})
}

type powerInput struct {
	VM     string `json:"vm"`
	Action string `json:"action"`
}

// The actions of the power script.
const (
	powerStart   = "start"
	powerTurnOff = "turn_off"
	powerResume  = "resume"
	powerSave    = "save"
	powerDiscard = "discard_saved"
	powerDelete  = "delete"
)

func (p *provider) power(ctx context.Context, id, what string) error {
	return p.call(ctx, scriptPower, powerInput{VM: id, Action: what}, nil)
}

// boot starts the machine, which also resumes a saved one.
func (p *provider) boot(message string) action.Step {
	return step("boot", func(ctx context.Context, _ *action.Run, s *session) error {
		s.phase("Booting")
		s.m.UI().Info(message)
		if err := p.power(ctx, s.m.ID(), powerStart); err != nil {
			return fmt.Errorf("start the machine: %w", err)
		}
		s.started = true
		return nil
	})
}

// waitForAddress waits until Hyper-V knows where the machine is.
func (p *provider) waitForAddress() action.Step {
	return inGuest("wait_for_ip_address", func(ctx context.Context, _ *action.Run, s *session) error {
		s.phase("Waiting for an address")
		cfg := s.m.Config()
		if cfg.SSH.Host.Or("") != "" {
			return nil
		}
		u := s.m.UI()
		seconds := cfg.VM.HyperV.IPAddressTimeout.V
		u.Output("Waiting for the machine to report its IP address...")
		u.Detail(fmt.Sprintf("Timeout: %d seconds", seconds))
		deadline := p.host.now().Add(time.Duration(seconds) * time.Second)
		var last error
		for {
			got, err := p.status(ctx, true)
			switch {
			case ctx.Err() != nil:
				return ctx.Err()
			case err != nil:
				last = err // Hyper-V is asked again
			case !is(got.State, stateStarting, stateRunning):
				return ErrBootBadState.With("valid", "starting, running").With("invalid", got.State)
			default:
				if address := pickAddress(got.Addresses); address != "" {
					u.Detail("IP: " + address)
					return nil
				}
			}
			if !p.host.now().Before(deadline) {
				return ErrIPTimeout.With("seconds", seconds).Wrap(last)
			}
			if err := p.host.wait(ctx, p.host.poll); err != nil {
				return err
			}
		}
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
		if err = p.awaitReady(ctx, c, timeout, []string{stateStarting, stateRunning}); err != nil {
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
			got, err := p.status(wait, false)
			// A question Hyper-V cannot answer just now is asked again.
			if err == nil && !slices.Contains(states, got.State) {
				bad = got.State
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
		return ErrBootTimeout.Wrap(err)
	}
	return fmt.Errorf("wait for the machine: %w", err)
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
		return p.power(ctx, s.m.ID(), powerResume)
	})
}

type importInput struct {
	Config      string   `json:"config"`
	BoxDisks    string   `json:"boxDisks"`
	Disks       []string `json:"disks"`
	DataDir     string   `json:"dataDir"`
	LinkedClone bool     `json:"linkedClone"`
}

// machineDirs are the directories Hyper-V puts into the data directory of a
// machine.
var machineDirs = []string{boxDisksDir, boxMachinesDir, boxSnapshotsDir}

// importStep makes the machine from the box, and takes it away again when "up"
// does not reach its end. A machine that has started and then fails with a
// reported error, such as a boot timeout, is kept to be looked at, and so is one
// that answered and then failed in any way but an interrupt. One that never
// started is removed, or the next "up" would use it without its settings.
type importStep struct {
	p *provider
	s *session // set by Call, for Recover
}

func (p *provider) importBox() action.Step {
	return action.Step{ID: stepID("import"), New: func() action.Middleware { return &importStep{p: p} }}
}

// holdsFiles reports whether there is anything but directories under dir.
func holdsFiles(dir string) (bool, error) {
	found := false
	err := filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("look into %q: %w", dir, err)
	}
	return found, nil
}

// Call implements action.Middleware.
func (i *importStep) Call(ctx context.Context, r *action.Run, next action.Next) error {
	s, ok := sessionKey.Get(r)
	if !ok || s.box == nil {
		return errNoSession
	}
	i.s = s
	s.phase("Importing the box")
	data := s.m.Data().Dir()
	// What is there belongs to a machine nothing is known about.
	for _, name := range machineDirs {
		dir := filepath.Join(data, name)
		if found, err := holdsFiles(dir); err != nil {
			return err
		} else if found {
			return ErrLeftover.With("path", dir)
		}
	}
	h := s.m.Config().VM.HyperV
	s.m.UI().Info(fmt.Sprintf("Importing base box '%s'...", s.box.Name))
	s.importing = true
	var made struct {
		ID      string   `json:"id"`
		Removed []string `json:"removed"`
	}
	err := i.p.call(ctx, scriptImport, importInput{
		Config: s.files.config, BoxDisks: s.files.diskDir, Disks: s.files.disks,
		DataDir: data, LinkedClone: h.LinkedClone.V,
	}, &made)
	if err != nil {
		return fmt.Errorf("import the box: %w", err)
	}
	if !machineID.MatchString(made.ID) {
		return fmt.Errorf("import the box: hyper-v gave %q as the ID of the machine", made.ID)
	}
	s.created = made.ID
	if err = s.m.SetID(ctx, made.ID); err != nil {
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
	for _, what := range made.Removed {
		s.m.UI().Warn("The machine of the box had " + what + ", which vgo took out.")
	}
	return next(ctx)
}

// Recover implements action.Recoverer.
func (i *importStep) Recover(ctx context.Context, r *action.Run, cause error) {
	s := i.s
	if s == nil || !s.importing {
		return
	}
	u := s.m.UI()
	if s.created == "" {
		if err := i.p.cleanUpImport(ctx, s); err != nil {
			u.Error(fmt.Sprintf("vgo could not clean up after the import: %v\nLook in Hyper-V Manager and in %s.",
				err, s.m.Data().Dir()))
		}
		return
	}
	if keepOnError(r) || (s.started && reported(cause)) || (s.ready && !abandoned(cause)) {
		u.Warn("The machine is kept. \"vgo destroy\" removes it.")
		return
	}
	if err := i.p.remove(ctx, s, s.created); err != nil {
		u.Error(fmt.Sprintf("vgo could not remove the machine it created (ID %s): %v\n"+
			"\"vgo destroy\" tries again.", s.created, err))
	}
}

// cleanUpImport deals with an import that was cut short before it answered. The
// directories held nothing before it, so what is in them now is its own.
func (p *provider) cleanUpImport(ctx context.Context, s *session) error {
	data := s.m.Data().Dir()
	var found struct {
		IDs []string `json:"ids"`
	}
	in := struct {
		DataDir string `json:"dataDir"`
	}{data}
	if err := p.call(ctx, scriptFind, in, &found); err != nil {
		return err
	}
	for _, id := range found.IDs {
		if err := p.turnOffAndDelete(ctx, id); err != nil {
			return err
		}
	}
	for _, name := range machineDirs {
		if err := os.RemoveAll(filepath.Join(data, name)); err != nil {
			return fmt.Errorf("remove what the import left: %w", err)
		}
	}
	return nil
}

func (p *provider) turnOffAndDelete(ctx context.Context, id string) error {
	got, err := p.statusOf(ctx, id, false)
	if err != nil {
		return err
	}
	switch got.State {
	case string(core.StateNotCreated):
		return nil
	case stateOff, stateSaved:
	default:
		if err := p.power(ctx, id, powerTurnOff); err != nil {
			return err
		}
	}
	return p.power(ctx, id, powerDelete)
}

// remove turns off and deletes a machine, and forgets it.
func (p *provider) remove(ctx context.Context, s *session, id string) error {
	if err := core.CleanFolders(ctx, p.Folders, s.m); err != nil {
		return err
	}
	s.m.UI().Info("Destroying VM and associated drives...")
	if err := p.turnOffAndDelete(ctx, id); err != nil {
		return err
	}
	return s.m.SetID(ctx, "")
}

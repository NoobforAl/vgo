// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

// setNameFile says that the machine has been given its name.
const setNameFile = "action_set_name"

// maxAdapters is how many network adapters every machine has.
const maxAdapters = 8

var notInName = regexp.MustCompile(`(?i)[^-a-z0-9_]`)

func (p *provider) setName() action.Step {
	return step("set_name", func(ctx context.Context, _ *action.Run, s *session) error {
		name := s.m.Config().VM.VirtualBox.Name.V
		_, err := s.m.Data().ReadFile(setNameFile)
		named := err == nil
		if name == "" {
			if named {
				return nil
			}
			prefix := filepath.Base(s.m.ProjectDir()) + "_" + s.m.Name()
			name = p.uniqueName(notInName.ReplaceAllString(prefix, ""))
		}

		vms, err := s.d.ListVMs(ctx)
		if err != nil {
			return err
		}
		set := false
		for _, vm := range vms {
			if vm.Name != name {
				continue
			}
			if vm.UUID != s.id() {
				return ErrNameExists.With("name", name)
			}
			set = true
		}
		if !set {
			s.m.UI().Info("Setting the name of the VM: " + name)
			if err := s.d.SetName(ctx, s.id(), name); err != nil {
				return err
			}
		}
		stamp := strconv.FormatInt(p.host.now().Unix(), 10)
		if err := s.m.Data().WriteFile(setNameFile, []byte(stamp)); err != nil {
			return fmt.Errorf("remember that the machine is named: %w", err)
		}
		return nil
	})
}

// saneDefaults sets what nearly every machine wants. As in Vagrant, a setting
// VirtualBox refuses does not stop the boot.
func (p *provider) saneDefaults() action.Step {
	return step("sane_defaults", func(ctx context.Context, _ *action.Run, s *session) error {
		attempt := func(what string, settings ...string) {
			if err := s.d.Modify(ctx, s.id(), settings...); err != nil {
				s.m.UI().Detail(fmt.Sprintf("Could not %s; going on without it: %v", what, err))
			}
		}
		attempt("enable rtcuseutc", "--rtcuseutc", "on")
		if s.m.Config().VM.VirtualBox.AutoNATDNSProxy.V {
			if p.dnsProxyWorks() {
				attempt("enable the NAT DNS proxy", "--natdnsproxy1", "on")
			} else {
				attempt("disable the NAT DNS proxy", "--natdnsproxy1", "off")
				attempt("disable the NAT DNS resolver", "--natdnshostresolver1", "off")
			}
		}
		// The boot fails anyway if the run was cancelled meanwhile.
		return ctx.Err()
	})
}

var localResolver = regexp.MustCompile(`(?m)^nameserver 127\.0\.(0|1)\.1\s*$`)

// dnsProxyWorks is false on a host whose resolver listens on localhost, which
// VirtualBox cannot pass on to a guest.
func (p *provider) dnsProxyWorks() bool {
	if p.Platform.OS == "windows" {
		return true
	}
	contents, err := p.host.readFile("/etc/resolv.conf")
	return err != nil || !localResolver.Match(contents)
}

// customize runs the commands the configuration asks for at one event.
func (p *provider) customize(event string) action.Step {
	name := "customize_" + strings.ReplaceAll(event, "-", "_")
	return step(name, func(ctx context.Context, _ *action.Run, s *session) error {
		var commands [][]string
		for _, c := range s.m.Config().VM.VirtualBox.Customizations {
			if c.Event != event {
				continue
			}
			args := make([]string, len(c.Command))
			for i, a := range c.Command {
				args[i] = a.Text
				if a.ID {
					if s.id() == "" {
						return ErrCustomization.With("command", "a command of the event "+event+" that needs :id")
					}
					args[i] = s.id()
				}
			}
			commands = append(commands, args)
		}
		if len(commands) == 0 {
			return nil
		}
		s.m.UI().Info(fmt.Sprintf("Running '%s' VM customizations...", event))
		for _, args := range commands {
			if err := s.d.Customize(ctx, args); err != nil {
				shown := strings.Join(args, " ")
				if p.Scrubber != nil {
					shown = p.Scrubber.Scrub(shown)
				}
				return ErrCustomization.With("command", shown).Wrap(err)
			}
		}
		return nil
	})
}

// boot starts the machine, which also resumes a saved one.
func (p *provider) boot(message string) action.Step {
	return step("boot", func(ctx context.Context, _ *action.Run, s *session) error {
		s.phase("Booting")
		mode := "headless"
		if s.m.Config().VM.VirtualBox.GUI.V {
			mode = "gui"
		}
		s.m.UI().Info(message)
		if err := s.d.Start(ctx, s.id(), mode); err != nil {
			return err
		}
		s.started = true
		// A running machine shows its ports, so others may choose now.
		if s.unlockPorts != nil {
			s.unlockPorts()
		}
		return nil
	})
}

// waitForMachine waits until the machine answers over SSH, or WinRM, while it
// stays in one of the states, then learns what runs in it and secures the login. The steps
// after it work in the machine over the same connection.
func (p *provider) waitForMachine(states ...string) action.Step {
	return around("wait_for_communicator", func(ctx context.Context, _ *action.Run, s *session, next action.Next) (err error) {
		s.phase("Waiting for the machine")
		cfg := s.m.Config()
		u := s.m.UI()
		if noCommunicator(cfg) {
			if err = p.startedUnreached(ctx, s, states); err != nil {
				return err
			}
			return next(ctx)
		}
		u.Output("Waiting for machine to boot. This may take a few minutes...")
		c, err := p.connect(s.m)
		if err != nil {
			return fmt.Errorf("set up the connection to the machine: %w", err)
		}
		defer closeComm(s, c)

		timeout := time.Duration(cfg.VM.BootTimeout.V) * time.Second
		log := p.Logger.With("machine", s.m.Name())
		log.DebugContext(ctx, "waiting for the machine to answer", "limit", timeout)
		if err = p.awaitReady(ctx, c, timeout, states); err != nil {
			return err
		}
		u.Output("Machine booted and ready!")
		log.DebugContext(ctx, "the machine answers; asking which system it runs")

		guest, err := p.DetectGuest(ctx, c, cfg.VM.Guest.V)
		if err != nil {
			// A Windows machine that cannot be asked is not ready for the
			// steps that follow.
			if cfg.SSH.InsertKey.V || cfg.UsesWinRM() {
				return orInterrupted(ctx, fmt.Errorf("detect the guest system: %w", err))
			}
			u.Warn("The guest system could not be detected: " + err.Error())
			s.comm, s.guestErr, s.ready = c, err, true
			return next(ctx)
		}
		// WinRM logs in with a password: there is no key to replace.
		if !cfg.UsesWinRM() {
			log.DebugContext(ctx, "securing the login of the machine")
			if err := p.SecureAccess(ctx, s.m, c, guest); err != nil {
				return orInterrupted(ctx, fmt.Errorf("secure the login of the machine: %w", err))
			}
		}
		s.comm, s.guest, s.ready = c, guest, true
		return next(ctx)
	})
}

// startedUnreached takes the place of the wait for a machine that cannot be
// reached: VirtualBox is all there is to ask.
func (p *provider) startedUnreached(ctx context.Context, s *session, states []string) error {
	state, err := p.State(ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(states, string(state.ID)) {
		return ErrBootBadState.With("valid", strings.Join(states, ", ")).With("invalid", state.ID)
	}
	s.m.UI().Warn("The machine uses the 'none' communicator. vgo has started it, but does not\n" +
		"wait for the system in it, so boot_timeout does not apply, does not check its\n" +
		"guest additions and leaves its login as the box has it.")
	if len(s.m.Config().VM.CloudInits) > 0 {
		s.m.UI().Warn("vgo does not wait for cloud-init either, so it does not learn whether it ran:\n" +
			"the user data is given to the machine again on every boot.")
	}
	return nil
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
		log, last := p.Logger.With("machine", p.m.Name()), ""
		for p.host.wait(wait, p.host.poll) == nil {
			state, err := p.State(wait)
			seen := string(state.ID)
			if err != nil {
				seen = "unknown: " + err.Error()
			}
			if seen != last {
				log.DebugContext(wait, "the state of the machine", "state", seen)
				last = seen
			}
			// A question VirtualBox cannot answer just now is asked again.
			if err == nil && !slices.Contains(states, string(state.ID)) {
				bad = string(state.ID)
				cancel()
				return
			}
		}
	})
	err := c.WaitReady(wait)
	expired := errors.Is(wait.Err(), context.DeadlineExceeded)
	cancel()
	p.Logger.DebugContext(ctx, "the wait for an answer is over", "machine", p.m.Name(), "answered", err == nil, "expired", expired)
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

// checkGuestAdditions warns when the guest additions of the box are missing or
// of another version than VirtualBox.
func (p *provider) checkGuestAdditions() action.Step {
	return step("check_guest_additions", func(ctx context.Context, _ *action.Run, s *session) error {
		// Without waiting for the machine there is nothing to ask yet.
		if cfg := s.m.Config(); !cfg.VM.VirtualBox.CheckGuestAdditions.V || noCommunicator(cfg) {
			return nil
		}
		u := s.m.UI()
		u.Output("Checking for guest additions in VM...")
		installed, err := s.d.GuestAdditionsVersion(ctx, s.id())
		switch {
		case ctx.Err() != nil:
			return err
		case err != nil:
			u.Warn("The version of the guest additions could not be read: " + err.Error())
		case installed == "":
			u.Detail("No guest additions were detected on the base box for this VM! Guest\n" +
				"additions are required for forwarded ports, shared folders, host only\n" +
				"networking, and more. If SSH fails on this machine, please install\n" +
				"the guest additions and repackage the box to continue.\n\n" +
				"This is not an error message; everything may continue to work properly,\n" +
				"in which case you may ignore this message.")
		case release(installed) != release(s.d.Version()):
			u.Detail(fmt.Sprintf("The guest additions on this VM do not match the installed version of\n"+
				"VirtualBox! In most cases this is fine, but in rare cases it can\n"+
				"prevent things such as shared folders from working properly. If you see\n"+
				"shared folder errors, please make sure the guest additions within the\n"+
				"virtual machine match the version of VirtualBox you have installed on\n"+
				"your host and reload your VM.\n\n"+
				"Guest Additions Version: %s\nVirtualBox Version: %s", installed, release(s.d.Version())))
		}
		return nil
	})
}

var majorMinor = regexp.MustCompile(`^(\d+\.\d+)\.\d+`)

// release is the major and minor part of a version such as "7.0.14_OSE".
func release(version string) string {
	if m := majorMinor.FindStringSubmatch(version); m != nil {
		return m[1]
	}
	return version
}

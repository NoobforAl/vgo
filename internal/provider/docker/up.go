// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui"
)

// portLock keeps two machines from choosing the same port.
const portLock = "docker-ports"

// upChain is Vagrant's action_up for a container.
func (p *provider) upChain() action.Chain {
	return append(action.Chain{p.prepareUp("Bringing machine '%s' up", false)}, p.startSteps()...)
}

// startSteps brings the container up from whatever it is now.
func (p *provider) startSteps() action.Chain {
	return action.Chain{
		p.inspectStep(),
		p.imageStep(),
		p.removeOutdated(),
		p.create(),
		p.start(),
		p.waitForRunning(),
		p.waitForCommunicator(),
		p.provision(),
	}
}

// prepareUp refuses what cannot be done before anything is created or changed.
func (p *provider) prepareUp(title string, reload bool) action.Step {
	return first("prepare_up", func(ctx context.Context, r *action.Run, next action.Next) (err error) {
		s, err := p.open(ctx, r)
		if err != nil {
			return err
		}
		if s.spec, err = p.check(ctx, request(r)); err != nil {
			return err
		}
		info, err := p.owned(ctx)
		if err != nil {
			return err
		}
		// A running container with no work to do shows no progress.
		if total := p.phases(info, reload, request(r)); total > 0 {
			s.task = p.Progress.Start(fmt.Sprintf(title, s.m.Name()), total, ui.Steps)
		}
		defer func() {
			if err == nil {
				s.done()
			}
			s.task.Finish(err)
		}()
		defer s.releasePorts()
		return next(ctx)
	})
}

// phases counts what "up" or "reload" is going to do with the container it
// finds: the calls of session.phase in the steps that follow.
func (p *provider) phases(info *container.InspectResponse, reload bool, req core.ProvisionRequest) int64 {
	_, built := p.m.Config().VM.Docker.BuildDir.Get()
	state := stateOf(info)
	running := !reload && state == stateRunning
	var n int64
	switch {
	case info == nil || (reload && built):
		n = 3 // prepare the image, create, start
	case reload || (state != stateRunning && state != statePaused):
		n = 1 // start
	}
	if p.usesSSH() && (!running || p.provisions(req)) {
		n++ // wait for the machine
	}
	return n
}

// provisions reports whether there are provisioners for this run.
func (p *provider) provisions(req core.ProvisionRequest) bool {
	return len(p.m.Config().VM.Provisioners) > 0 && req.Mode != core.ProvisionDisabled
}

// check reads the configuration and reports what the provider cannot do.
func (p *provider) check(ctx context.Context, req core.ProvisionRequest) (*spec, error) {
	vm := &p.m.Config().VM
	if vm.Docker.Image.V == "" && vm.Docker.BuildDir.State != config.Set {
		return nil, ErrNoImage.With("name", p.m.Name())
	}
	if err := p.checkNetworks(); err != nil {
		return nil, err
	}
	out, err := p.spec()
	if err != nil {
		return nil, err
	}
	if p.usesSSH() && len(vm.Provisioners) > 0 {
		if err := p.Provisioning.Check(ctx, p.m, req); err != nil {
			return nil, fmt.Errorf("check the provisioners: %w", err)
		}
	}
	return out, nil
}

// usesSSH reports whether vgo reaches into the container.
func (p *provider) usesSSH() bool {
	cfg := p.m.Config()
	return cfg.VM.Docker.HasSSH.V && cfg.VM.Communicator.Or("ssh") != "none"
}

// inspectStep looks at the container there is.
func (p *provider) inspectStep() action.Step {
	return step("inspect", func(ctx context.Context, _ *action.Run, s *session) error {
		info, err := p.owned(ctx)
		if err != nil {
			return err
		}
		s.info = info
		s.wasRunning = !s.reload && stateOf(info) == stateRunning
		// As in Vagrant, "reload" builds again and makes the container anew.
		_, built := s.m.Config().VM.Docker.BuildDir.Get()
		s.recreate = info != nil && s.reload && built
		if info != nil && !s.recreate {
			if was := info.Config.Labels[labelConfig]; was != "" && was != p.digest(s.spec) {
				s.m.UI().Warn("The settings of the container have changed since it was made, and a\n" +
					"container cannot be changed. Run `vgo destroy` and `vgo up` to apply them.")
			}
		}
		return nil
	})
}

// imageStep pulls or builds the image of a container that is about to be made.
func (p *provider) imageStep() action.Step {
	return step("image", func(ctx context.Context, _ *action.Run, s *session) (err error) {
		if s.info != nil && !s.recreate {
			return nil
		}
		s.phase("Preparing the image")
		if s.oldImage, err = p.read(imageFile); err != nil {
			return err
		}
		s.image, err = p.image(ctx, s.api, s.m.UI())
		return err
	})
}

// removeOutdated removes the container that is made anew, and the image of an
// earlier build.
func (p *provider) removeOutdated() action.Step {
	return step("remove_outdated", func(ctx context.Context, _ *action.Run, s *session) error {
		if s.recreate {
			if err := p.remove(ctx, s); err != nil {
				return err
			}
			s.info = nil
		}
		if s.info == nil && s.oldImage != "" && s.oldImage != s.image {
			if err := p.removeImage(ctx, s.api, s.m.UI(), s.oldImage); err != nil {
				s.m.UI().Warn(err.Error())
			}
		}
		return nil
	})
}

// createStep makes the container and takes it away again when "up" fails.
type createStep struct {
	p *provider
	s *session
}

func (p *provider) create() action.Step {
	return action.Step{ID: stepID("create"), New: func() action.Middleware { return &createStep{p: p} }}
}

// Call implements action.Middleware.
func (c *createStep) Call(ctx context.Context, r *action.Run, next action.Next) error {
	s, ok := sessionKey.Get(r)
	if !ok {
		return errNoSession
	}
	c.s = s
	if s.info == nil {
		s.phase("Creating the container")
		wait, cancel := interruptible(ctx)
		err := c.p.createContainer(wait, s)
		cancel()
		if err != nil {
			return orInterrupted(ctx, err)
		}
	}
	return next(ctx)
}

// Recover implements action.Recoverer.
func (c *createStep) Recover(ctx context.Context, r *action.Run, cause error) {
	s := c.s
	if s == nil {
		return
	}
	u := s.m.UI()
	if s.createdID == "" && s.creating != "" {
		// The creation was cut off: the label says whether it left a container.
		s.createdID = c.p.leftover(ctx, s)
	}
	if s.createdID != "" {
		if keepOnError(r) || (s.started && reported(cause)) || (s.ready && !abandoned(cause)) {
			u.Warn("The container is kept. \"vgo destroy\" removes it.")
			return
		}
		u.Info("Removing the container...")
		if _, err := s.api.ContainerRemove(ctx, s.createdID,
			client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); err != nil {
			u.Error(fmt.Sprintf("vgo could not remove the container it made (ID %s): %v\n"+
				"\"vgo destroy\" tries again.", short(s.createdID), err))
			return
		}
		defer func() {
			if err := s.m.SetID(ctx, ""); err != nil {
				u.Error(err.Error())
			}
		}()
	}
	if len(s.made) > 0 {
		if err := c.p.removeNetworks(ctx, s.api, u, s.made); err != nil {
			u.Error(err.Error())
		}
	}
}

// leftover returns the ID of the container of the name being made, when it
// carries the label of this machine and was not there before.
func (p *provider) leftover(ctx context.Context, s *session) string {
	res, err := s.api.ContainerInspect(ctx, s.creating, client.ContainerInspectOptions{})
	if err != nil || res.Container.Config == nil {
		return ""
	}
	token, err := p.read(ownerFile)
	if err != nil || token == "" || res.Container.Config.Labels[labelOwner] != token {
		return ""
	}
	return res.Container.ID
}

func (s *session) releasePorts() {
	if s.unlockPorts != nil {
		s.unlockPorts()
		s.unlockPorts = nil
	}
}

// lock takes a lock of vgo's home and returns what releases it.
func (p *provider) lock(ctx context.Context, name string) (func(), error) {
	l, err := p.Home.Lock(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("wait for other work with Docker: %w", err)
	}
	return func() {
		// The lock ends with the process whatever this says.
		_ = l.Unlock()
	}, nil
}

func (p *provider) createContainer(ctx context.Context, s *session) (err error) {
	u := s.m.UI()
	labels, err := p.labels()
	if err != nil {
		return err
	}
	labels[labelConfig] = p.digest(s.spec)

	want := *s.spec
	want.Ports = slices.Clone(want.Ports)
	want.Binds = slices.Clone(want.Binds)
	want.Image, want.Labels = s.image, labels
	if want.Name == "" {
		want.Name = p.containerName()
	}

	if len(want.Ports) > 0 {
		if s.unlockPorts, err = p.lock(ctx, portLock); err != nil {
			return err
		}
		if err = p.assignPorts(ctx, s, &want); err != nil {
			return err
		}
	}
	if err = prepareBinds(want.Binds); err != nil {
		return err
	}
	if err = remoteBinds(p.remote, want.Binds); err != nil {
		return err
	}
	if p.remote != "" && len(want.Binds) > 0 {
		u.Warn("The Docker engine runs on " + p.remote + ": the paths of synced folders and\n" +
			"volumes are paths of that computer, not of this one.")
	}

	unlockNetworks := func() {}
	if len(p.privateNetworks()) > 0 {
		if unlockNetworks, err = p.lock(ctx, networkLock); err != nil {
			return err
		}
	}
	defer unlockNetworks()
	networks, made, err := p.attachNetworks(ctx, s.api, u)
	s.made = made
	if err != nil {
		return err
	}

	u.Info("Creating the container...")
	s.creating = want.Name
	u.Detail("  Name: " + want.Name)
	u.Detail(" Image: " + want.Image)
	if len(want.Cmd) > 0 {
		u.Detail("   Cmd: " + p.scrub(strings.Join(want.Cmd, " ")))
	}
	for _, b := range want.Binds {
		u.Detail("Volume: " + b.String())
	}
	for _, port := range portStrings(want.Ports) {
		u.Detail("  Port: " + port)
	}

	// A new container has the key of its image again.
	if err = s.m.Data().RemoveFile(privateKeyFile); err != nil {
		return fmt.Errorf("remove the key of the old container: %w", err)
	}
	engine, err := engineID(ctx, s.api)
	if err != nil {
		return err
	}
	if err = p.write(engineFile, engine); err != nil {
		return err
	}
	id, err := p.makeContainer(ctx, s.api, &want)
	if err != nil {
		return err
	}
	s.createdID = id
	if err := s.m.SetID(ctx, id); err != nil {
		return err
	}
	if err := p.connect(ctx, s.api, id, networks, u); err != nil {
		return err
	}
	u.Detail("Container created: " + short(id))
	return nil
}

// makeContainer creates the container through the API, or with create_args
// through the docker program, which alone understands them.
func (p *provider) makeContainer(ctx context.Context, api client.APIClient, s *spec) (string, error) {
	if len(s.CreateArgs) > 0 {
		out, err := p.runProgram(ctx, s.arguments()...)
		if err != nil {
			return "", err
		}
		// The ID is the last line; a pull would write before it.
		lines := strings.Fields(out)
		if len(lines) == 0 {
			return "", errors.New("docker create did not name the container it made")
		}
		return lines[len(lines)-1], nil
	}
	cfg, host, err := s.request()
	if err != nil {
		return "", err
	}
	res, err := api.ContainerCreate(ctx, client.ContainerCreateOptions{Name: s.Name, Config: cfg, HostConfig: host})
	if err != nil {
		return "", fmt.Errorf("create the container %q: %w", s.Name, err)
	}
	for _, w := range res.Warnings {
		p.m.UI().Warn(w)
	}
	return res.ID, nil
}

type usedPort struct {
	ip       string
	port     int
	protocol string
}

// assignPorts checks the host ports of the forwarded ports and moves those
// that collide and may be moved.
func (p *provider) assignPorts(ctx context.Context, s *session, want *spec) error {
	list, err := s.api.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return fmt.Errorf("list the running containers: %w", err)
	}
	var used []usedPort
	for _, c := range list.Items {
		for _, port := range c.Ports {
			if port.PublicPort == 0 {
				continue
			}
			ip := ""
			if port.IP.IsValid() && !port.IP.IsUnspecified() {
				ip = port.IP.String()
			}
			used = append(used, usedPort{ip: ip, port: int(port.PublicPort), protocol: port.Type})
		}
	}
	overlap := func(a, b string) bool {
		return a == "" || b == "" || a == "0.0.0.0" || b == "0.0.0.0" || a == b
	}
	taken := func(x publish, port int) bool {
		if slices.ContainsFunc(used, func(u usedPort) bool {
			return u.port == port && u.protocol == x.Protocol && overlap(u.ip, x.HostIP)
		}) {
			return true
		}
		// The ports of another computer cannot be tried from here.
		return x.Protocol == "tcp" && p.remote == "" && p.host.portInUse(ctx, x.HostIP, port)
	}
	wanted := map[int]bool{}
	for _, x := range want.Ports {
		wanted[x.Host] = true
	}

	usable := s.m.Config().VM.UsablePortRange.V
	for i, x := range want.Ports {
		if !x.forwarded || !taken(x, x.Host) {
			continue
		}
		if !x.autoCorrect {
			return ErrPortCollision.With("port", x.Host)
		}
		free := 0
		for port := usable.Lo; port <= usable.Hi; port++ {
			if !wanted[port] && !taken(x, port) {
				free = port
				break
			}
		}
		if free == 0 {
			return ErrNoFreePort.With("port", x.Host)
		}
		s.m.UI().Info(fmt.Sprintf("Fixed port collision for %d => %d. Now on port %d.", x.Container, x.Host, free))
		want.Ports[i].Host = free
		wanted[free] = true
	}
	return nil
}

// start starts the container, or lets a paused one go on.
func (p *provider) start() action.Step {
	return step("start", func(ctx context.Context, _ *action.Run, s *session) error {
		defer s.releasePorts()
		id := s.m.ID()
		switch stateOf(s.info) {
		case stateRunning:
			if s.reload {
				break
			}
			s.m.UI().Info("The container is already running.")
			return nil
		case statePaused:
			s.m.UI().Info("Unpausing the container...")
			if _, err := s.api.ContainerUnpause(ctx, id, client.ContainerUnpauseOptions{}); err != nil {
				return fmt.Errorf("unpause the container: %w", err)
			}
			return nil
		}
		s.phase("Starting")
		s.m.UI().Info("Starting container...")
		if _, err := s.api.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
			return fmt.Errorf("start the container: %w", err)
		}
		s.started = true
		return nil
	})
}

// waitForRunning is Vagrant's WaitForRunning: a container whose command ends at
// once is a failure unless remains_running is false.
func (p *provider) waitForRunning() action.Step {
	return step("wait_for_running", func(ctx context.Context, _ *action.Run, s *session) error {
		if !s.started || !s.m.Config().VM.Docker.RemainsRunning.V {
			return nil
		}
		deadline := p.host.now().Add(30 * time.Second)
		if err := p.host.wait(ctx, p.host.settle); err != nil {
			return err
		}
		for {
			info, err := p.inspect(ctx)
			if err != nil {
				return err
			}
			switch state := stateOf(info); {
			case state == stateRunning:
				return nil
			case state == stateStopped:
				return ErrStateStopped.With("code", info.State.ExitCode).With("output", p.lastOutput(ctx, s, info.Config.Tty))
			case p.host.now().After(deadline):
				return ErrStateNotRunning.With("state", state)
			}
			if err := p.host.wait(ctx, p.host.poll); err != nil {
				return err
			}
		}
	})
}

// lastOutput returns the end of the log of the container, for a message.
func (p *provider) lastOutput(ctx context.Context, s *session, tty bool) string {
	logs, err := s.api.ContainerLogs(ctx, s.m.ID(),
		client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(10)})
	if err != nil {
		return "(the log could not be read: " + err.Error() + ")"
	}
	defer func() { _ = logs.Close() }()
	var out strings.Builder
	if tty {
		_, err = io.Copy(&out, logs)
	} else {
		_, err = stdcopy.StdCopy(&out, &out, logs)
	}
	if err != nil {
		return "(the log could not be read: " + err.Error() + ")"
	}
	if out.Len() == 0 {
		return "(none)"
	}
	return p.scrub(strings.TrimRight(out.String(), "\r\n"))
}

// waitForCommunicator waits until the container answers over SSH, then learns
// what runs in it and secures the login. The steps after it use the same
// connection.
func (p *provider) waitForCommunicator() action.Step {
	return around("wait_for_communicator", func(ctx context.Context, r *action.Run, s *session, next action.Next) (err error) {
		cfg := s.m.Config()
		u := s.m.UI()
		provisioning := p.provisions(request(r))
		if !p.usesSSH() {
			if provisioning {
				u.Warn("Provisioners will not be run since the container doesn't support SSH.\n" +
					"Set has_ssh to true for an image with an SSH server.")
			}
			return next(ctx)
		}
		// A container that ran already is only reached when there is work in it.
		if s.wasRunning && !provisioning {
			return next(ctx)
		}
		s.phase("Waiting for the machine")
		u.Output("Waiting for machine to boot. This may take a few minutes...")
		c, err := p.Connect(s.m, p.SSHInfo)
		if err != nil {
			return fmt.Errorf("set up the connection to the machine: %w", err)
		}
		defer func() {
			if closeErr := c.Close(); closeErr != nil {
				u.Detail("Closing the connection to the machine: " + closeErr.Error())
			}
		}()
		if err = p.awaitReady(ctx, c, time.Duration(cfg.VM.BootTimeout.V)*time.Second); err != nil {
			return err
		}
		u.Output("Machine booted and ready!")

		guest, err := p.DetectGuest(ctx, c, cfg.VM.Guest.V)
		if err != nil {
			if cfg.SSH.InsertKey.V || provisioning {
				return orInterrupted(ctx, fmt.Errorf("detect the guest system: %w", err))
			}
			u.Warn("The guest system could not be detected: " + err.Error())
			s.comm, s.guestErr, s.ready = c, err, true
			return next(ctx)
		}
		if !s.wasRunning {
			if err := p.SecureAccess(ctx, s.m, c, guest); err != nil {
				return orInterrupted(ctx, fmt.Errorf("secure the login of the machine: %w", err))
			}
		}
		s.comm, s.guest, s.ready = c, guest, true
		return next(ctx)
	})
}

// awaitReady waits for the communicator, and gives up when the time is over,
// the container stops or the run is interrupted.
func (p *provider) awaitReady(ctx context.Context, c core.Communicator, timeout time.Duration) error {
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
			info, err := p.inspect(wait)
			// A question Docker cannot answer just now is asked again.
			if state := stateOf(info); err == nil && state != stateRunning && state != stateRestarting {
				bad = state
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
		return ErrBootBadState.With("state", bad)
	case err == nil:
		return nil
	case expired:
		return ErrBootTimeout.Wrap(err)
	}
	return fmt.Errorf("wait for the machine: %w", err)
}

// provision runs the provisioners in the container the step before reached.
func (p *provider) provision() action.Step {
	return step("provision", func(ctx context.Context, r *action.Run, s *session) error {
		if s.comm == nil {
			return nil
		}
		req := request(r)
		if len(s.m.Config().VM.Provisioners) > 0 && req.Mode != core.ProvisionDisabled {
			if s.guest == nil {
				return fmt.Errorf("run the provisioners: the guest system is not known: %w", s.guestErr)
			}
			s.task.Describe("Provisioning")
		}
		err := p.Provisioning.Run(ctx, core.ProvisionTarget{
			Machine: s.m, Communicator: s.comm, Guest: s.guest,
			// A container does not reboot, so there is nothing to put back.
			AfterReboot: func(context.Context) error { return nil },
		}, req)
		if err != nil {
			return fmt.Errorf("provision the machine: %w", err)
		}
		return nil
	})
}

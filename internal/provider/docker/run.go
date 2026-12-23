// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package docker

import (
	"context"
	"errors"
	"fmt"
	"slices"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

var errNoRunRequest = errors.New("docker: run_command was not told what to run")

// runChain is Vagrant's action_run_command: a second container of the machine,
// for one command.
func (p *provider) runChain() action.Chain {
	return action.Chain{p.prepareRun(), p.runImage(), p.runCommand()}
}

func (p *provider) prepareRun() action.Step {
	return first("prepare_run", func(ctx context.Context, r *action.Run, next action.Next) error {
		s, err := p.open(ctx, r)
		if err != nil {
			return err
		}
		if _, ok := core.ContainerRunKey.Get(r); !ok {
			return errNoRunRequest
		}
		if s.spec, err = p.check(ctx, core.ProvisionRequest{Mode: core.ProvisionDisabled}); err != nil {
			return err
		}
		return next(ctx)
	})
}

// runImage takes the image of the container the machine has, else pulls or
// builds one.
func (p *provider) runImage() action.Step {
	return step("run_image", func(ctx context.Context, _ *action.Run, s *session) error {
		built, err := p.read(imageFile)
		if err != nil {
			return err
		}
		if built != "" {
			switch _, err = s.api.ImageInspect(ctx, built); {
			case err == nil:
				s.image = built
				return nil
			case !cerrdefs.IsNotFound(err):
				return fmt.Errorf("look for the image vgo built: %w", err)
			}
		}
		s.image, err = p.image(ctx, s.api, s.m.UI())
		return err
	})
}

func (p *provider) runCommand() action.Step {
	return step("run", func(ctx context.Context, r *action.Run, s *session) error {
		req, ok := core.ContainerRunKey.Get(r)
		if !ok {
			return errNoRunRequest
		}
		return p.run(ctx, s, req)
	})
}

func (p *provider) run(ctx context.Context, s *session, req *core.ContainerRun) (err error) {
	u := s.m.UI()
	labels, err := p.labels()
	if err != nil {
		return err
	}
	labels[labelRun] = "true"

	want := *s.spec
	want.Image, want.Labels = s.image, labels
	if want.Name == "" {
		want.Name = p.containerName()
	}
	// A name of its own, and no port: the machine may be running beside it.
	want.Name = fmt.Sprintf("%s_%d_%d", want.Name, p.host.now().Unix(), randomNumber(10000))
	want.Ports = nil
	want.Binds = slices.Clone(want.Binds)
	if len(req.Command) > 0 {
		want.Cmd = req.Command
	}
	want.TTY = req.TTY
	want.Stdin = req.Interactive && !req.Detach
	want.AutoRemove = req.Remove
	if err = prepareBinds(want.Binds); err != nil {
		return err
	}

	u.Info("Creating the container...")
	u.Detail("  Name: " + want.Name)
	u.Detail(" Image: " + want.Image)
	id, err := p.makeContainer(ctx, s.api, &want)
	if err != nil {
		return err
	}

	// What an interrupt or a failure leaves behind is taken away again. A
	// container that never started is of no use to anybody.
	finished, started := false, false
	defer func() {
		if finished {
			return
		}
		cleanup := context.WithoutCancel(ctx)
		var cleanupErr error
		switch {
		case req.Remove || !started:
			_, cleanupErr = s.api.ContainerRemove(cleanup, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		default:
			timeout := s.m.Config().VM.Docker.StopTimeout.V
			_, cleanupErr = s.api.ContainerStop(cleanup, id, client.ContainerStopOptions{Timeout: &timeout})
		}
		if cleanupErr != nil && !cerrdefs.IsNotFound(cleanupErr) && !cerrdefs.IsConflict(cleanupErr) {
			u.Warn(fmt.Sprintf("The container %s may be left behind: %v", short(id), cleanupErr))
		}
	}()

	if req.Detach {
		if _, err = s.api.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
			return fmt.Errorf("start the container: %w", err)
		}
		finished = true
		u.Detail("Container is started detached: " + short(id))
		return nil
	}

	input := want.Stdin && req.Streams.Stdin != nil
	attached, err := s.api.ContainerAttach(ctx, id, client.ContainerAttachOptions{
		Stream: true, Stdin: input, Stdout: true, Stderr: true,
	})
	if err != nil {
		return fmt.Errorf("attach to the container: %w", err)
	}
	defer attached.Close()
	// Asked before the start, so that a container that removes itself is not
	// gone before its exit status is known.
	condition := container.WaitConditionNextExit
	if req.Remove {
		condition = container.WaitConditionRemoved
	}
	wait := s.api.ContainerWait(ctx, id, client.ContainerWaitOptions{Condition: condition})
	if _, err := s.api.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return fmt.Errorf("start the container: %w", err)
	}
	started = true
	if req.TTY {
		sizing, stop := context.WithCancel(ctx)
		defer stop()
		go followSize(sizing, req.Streams, func(ctx context.Context, columns, rows uint) error {
			_, err := s.api.ContainerResize(ctx, id, client.ContainerResizeOptions{Width: columns, Height: rows})
			if err != nil {
				return fmt.Errorf("resize the terminal: %w", err)
			}
			return nil
		})
	}
	if err := stream(ctx, attached.HijackedResponse, req.Streams, input, req.TTY); err != nil {
		return err
	}
	select {
	case res := <-wait.Result:
		if res.Error != nil && res.Error.Message != "" {
			return fmt.Errorf("run the command: %s", res.Error.Message)
		}
		req.ExitCode = int(res.StatusCode)
	case err := <-wait.Error:
		return fmt.Errorf("wait for the command: %w", err)
	case <-ctx.Done():
		return fmt.Errorf("wait for the command: %w", ctx.Err())
	}
	finished = true
	return nil
}

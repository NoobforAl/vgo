// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package docker

import (
	"context"
	"fmt"
	"io"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// stream connects the streams of a program in a container until its output
// ends. With a terminal everything comes out of Stdout.
func stream(ctx context.Context, conn client.HijackedResponse, s core.Streams, input, tty bool) error {
	// The connection does not watch the context by itself.
	stop := context.AfterFunc(ctx, conn.Close)
	defer stop()

	if input && s.Stdin != nil {
		// Reading a terminal cannot be called off, so nothing waits for this.
		go func() {
			if _, err := io.Copy(conn.Conn, s.Stdin); err == nil {
				// The program sees the end of its input.
				_ = conn.CloseWrite()
			}
		}()
	}
	var err error
	if tty {
		_, err = io.Copy(orDiscard(s.Stdout), conn.Reader)
	} else {
		_, err = stdcopy.StdCopy(orDiscard(s.Stdout), orDiscard(s.Stderr), conn.Reader)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("the output of the container was cut off: %w", ctx.Err())
	}
	if err != nil {
		return fmt.Errorf("read the output of the container: %w", err)
	}
	return nil
}

// running returns the client and the ID of the running container of the
// machine.
func (p *provider) running(ctx context.Context) (client.APIClient, string, error) {
	info, err := p.owned(ctx)
	if err != nil {
		return nil, "", err
	}
	if stateOf(info) != stateRunning {
		return nil, "", ErrNotRunning.With("name", p.m.Name())
	}
	api, err := p.client(ctx)
	if err != nil {
		return nil, "", err
	}
	return api, info.ID, nil
}

// ExecContainer runs a program in the running container and returns its exit
// status.
func (p *provider) ExecContainer(ctx context.Context, c core.ContainerCommand, s core.Streams) (int, error) {
	command := c.Command
	if len(command) == 0 {
		command = p.m.Config().VM.Docker.Cmd.V
	}
	if len(command) == 0 {
		return 0, ErrNoCommand
	}
	api, id, err := p.running(ctx)
	if err != nil {
		return 0, err
	}
	input := c.Interactive && s.Stdin != nil && !c.Detach
	made, err := api.ExecCreate(ctx, id, client.ExecCreateOptions{
		Cmd: command, User: c.User, TTY: c.TTY,
		AttachStdin: input, AttachStdout: !c.Detach, AttachStderr: !c.Detach,
	})
	if err != nil {
		return 0, fmt.Errorf("prepare the command in the container: %w", err)
	}
	if c.Detach {
		if _, err = api.ExecStart(ctx, made.ID, client.ExecStartOptions{Detach: true, TTY: c.TTY}); err != nil {
			return 0, fmt.Errorf("start the command in the container: %w", err)
		}
		return 0, nil
	}
	attached, err := api.ExecAttach(ctx, made.ID, client.ExecAttachOptions{TTY: c.TTY})
	if err != nil {
		return 0, fmt.Errorf("start the command in the container: %w", err)
	}
	defer attached.Close()
	if err := stream(ctx, attached.HijackedResponse, s, input, c.TTY); err != nil {
		return 0, err
	}
	// The output can end a moment before the engine knows the exit status.
	for {
		res, err := api.ExecInspect(ctx, made.ID, client.ExecInspectOptions{})
		if err != nil {
			return 0, fmt.Errorf("ask for the exit status of the command: %w", err)
		}
		if !res.Running {
			return res.ExitCode, nil
		}
		if err := p.host.wait(ctx, p.host.poll); err != nil {
			return 0, err
		}
	}
}

// ContainerLogs writes the log of the container. With follow it goes on until
// the container stops or ctx ends.
func (p *provider) ContainerLogs(ctx context.Context, follow bool, s core.Streams) error {
	info, err := p.owned(ctx)
	if err != nil {
		return err
	}
	if info == nil {
		p.m.UI().Info(notCreated)
		return nil
	}
	api, err := p.client(ctx)
	if err != nil {
		return err
	}
	logs, err := api.ContainerLogs(ctx, info.ID,
		client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Follow: follow})
	if err != nil {
		return fmt.Errorf("read the log of the container: %w", err)
	}
	defer func() { _ = logs.Close() }()

	if info.Config.Tty {
		_, err = io.Copy(orDiscard(s.Stdout), logs)
	} else {
		_, err = stdcopy.StdCopy(orDiscard(s.Stdout), orDiscard(s.Stderr), logs)
	}
	if ctx.Err() != nil {
		return action.ErrInterrupted.Wrap(ctx.Err())
	}
	if err != nil {
		return fmt.Errorf("read the log of the container: %w", err)
	}
	return nil
}

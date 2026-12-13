// Package dockerrun implements "vgo docker-run".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package dockerrun

import (
	"context"
	"errors"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/dockerexec"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo docker-run [options] [name|id] -- [command] [args]"

var errCommandRequired = apperr.New("docker_run_command_required",
	"`vgo docker-run` requires a command to execute. This command\n"+
		"must be specified after a `--` in the command line. This is used\n"+
		"to separate possible machine names and options from the actual\n"+
		"command to execute. An example is shown below:\n\n"+
		"  vgo docker-run web -- rails new .")

// Command returns "vgo docker-run".
func Command(registry core.Registry) cli.Command {
	return command(registry, dockerexec.Local{})
}

func command(registry core.Registry, t dockerexec.Terminal) cli.Command {
	return cli.Command{
		Name:     "docker-run",
		Synopsis: "run a one-off command in the context of a container",
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry, t)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry, t dockerexec.Terminal) (int, error) {
	own, line, split := dockerexec.Split(inv)
	fs := pflag.NewFlagSet("docker-run", pflag.ContinueOnError)
	detach := project.Negatable(fs, "detach", false, "Run in the background")
	// "--no-tty" is a global option, so it is not one of this command.
	tty := fs.BoolP("tty", "t", false, "Allocate a pty")
	remove := dockerexec.Switch(fs, "rm", "r", true, "Remove container after execution")
	names, done, err := own.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	// "--" with nothing after it asks for the command of the machine.
	if !split {
		return 1, errCommandRequired
	}
	req := core.ContainerRun{
		ContainerCommand: core.ContainerCommand{
			Command: line, TTY: *tty, Detach: detach.Value,
			// As in Vagrant, a terminal comes with input.
			Interactive: *tty && !detach.Value,
		},
		Remove: *remove,
	}

	sel, err := dockerexec.Select(ctx, inv, registry, names, req.TTY)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	// Every machine is checked before the first container is made.
	if err = sel.Validate(inv.UI); err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}

	ran := false
	for _, m := range sel.Machines {
		if ctx.Err() != nil {
			return 1, action.ErrInterrupted.Wrap(ctx.Err())
		}
		if _, ok := m.Provider().(core.ContainerProvider); !ok {
			m.UI().Output(dockerexec.NotDocker)
			continue
		}
		ran = true
		// The first program that fails ends the command with its status.
		if code, err := start(ctx, inv, t, m, req); err != nil || code != 0 {
			return code, err
		}
	}
	// A command that ran nowhere did not succeed.
	if !ran {
		return 1, nil
	}
	return 0, nil
}

// start runs the program in a container of its own, beside one machine.
func start(ctx context.Context, inv *cli.Invocation, t dockerexec.Terminal, m *core.Machine,
	req core.ContainerRun,
) (code int, err error) {
	ctx, s, done, err := dockerexec.Connect(ctx, inv, t, req.ContainerCommand,
		dockerexec.NewLines(m.UI().Detail), dockerexec.NewLines(m.UI().Detail))
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	defer func() {
		if doneErr := done(); doneErr != nil {
			code, err = 1, errors.Join(err, doneErr)
		}
	}()
	req.Streams = s
	err = m.Action(ctx, "run_command", func(r *action.Run) {
		core.ContainerRunKey.Set(r, &req)
	})
	switch {
	case ctx.Err() != nil:
		return 1, action.ErrInterrupted.Wrap(ctx.Err())
	case err != nil:
		return 1, err //nolint:wrapcheck // already a message for the user
	case req.Detach:
		return 0, nil
	}
	return req.ExitCode, nil
}

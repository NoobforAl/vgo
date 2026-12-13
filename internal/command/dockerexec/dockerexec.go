// Package dockerexec implements "vgo docker-exec".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package dockerexec

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo docker-exec [options] [name|id] -- <command> [args]"

const (
	notRunning = "The container is not running. Skipping."
	noPrefix   = "Warning: --prefix does nothing with -t: the output of a terminal is shown as it is."
)

var (
	errCommandRequired = apperr.New("docker_exec_command_required",
		"The \"docker-exec\" command requires a command to execute. This command\n"+
			"must be specified after a \"--\" in the command line. This is used to\n"+
			"separate machine name and options from the actual command to execute.\n"+
			"An example is shown below:\n\n"+
			"  $ vgo docker-exec -t nginx -- bash").
		WithClass("VagrantPlugins::DockerProvider::Errors::ExecCommandRequired")
	errOneInput = apperr.New("docker_exec_one_input",
		"-i sends standard input to the container, and it can go to one machine\n"+
			"only. Name the machine.")
)

// Command returns "vgo docker-exec".
func Command(registry core.Registry) cli.Command {
	return command(registry, Local{})
}

func command(registry core.Registry, t Terminal) cli.Command {
	return cli.Command{
		Name:     "docker-exec",
		Synopsis: "attach to an already-running docker container",
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry, t)
		},
	}
}

// request is what the command line asked for.
type request struct {
	core.ContainerCommand
	prefix bool
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry, t Terminal) (int, error) {
	own, line, _ := Split(inv)
	fs := pflag.NewFlagSet("docker-exec", pflag.ContinueOnError)
	detach := project.Negatable(fs, "detach", false, "Run in the background")
	interactive := Switch(fs, "interactive", "i", false, "Keep STDIN open even if not attached")
	// "--no-tty" is a global option, so it is not one of this command.
	tty := fs.BoolP("tty", "t", false, "Allocate a pty")
	user := fs.StringP("user", "u", "", "User or UID")
	prefix := project.Negatable(fs, "prefix", true, "Prefix output with machine names")
	names, done, err := own.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	if len(line) == 0 {
		return 1, errCommandRequired
	}
	if *tty && prefix.Given && prefix.Value {
		inv.UI.Warn(noPrefix)
	}
	req := request{
		ContainerCommand: core.ContainerCommand{
			Command: line, User: *user, Interactive: *interactive, TTY: *tty, Detach: detach.Value,
		},
		prefix: prefix.Value,
	}

	sel, err := Select(ctx, inv, registry, names, req.TTY)
	if err != nil {
		return 1, err
	}
	if req.Interactive && !req.Detach && len(sel.Machines) > 1 {
		return 1, errOneInput
	}

	ran := false
	for _, m := range sel.Machines {
		if ctx.Err() != nil {
			return 1, action.ErrInterrupted.Wrap(ctx.Err())
		}
		containers, ok := m.Provider().(core.ContainerProvider)
		if !ok {
			m.UI().Output(NotDocker)
			continue
		}
		st, err := m.State(ctx)
		if err != nil {
			return 1, err //nolint:wrapcheck // already names the machine
		}
		if st.ID != project.Running {
			m.UI().Output(notRunning)
			continue
		}
		ran = true
		// The first program that fails ends the command with its status.
		if code, err := execute(ctx, inv, t, m, containers, req); err != nil || code != 0 {
			return code, err
		}
	}
	// A command that ran nowhere did not succeed.
	if !ran {
		return 1, nil
	}
	return 0, nil
}

// execute runs the program in the container of one machine.
func execute(ctx context.Context, inv *cli.Invocation, t Terminal, m *core.Machine,
	containers core.ContainerProvider, req request,
) (code int, err error) {
	var stdout, stderr = inv.Stdout, inv.Stderr
	if req.prefix {
		stdout, stderr = NewLines(m.UI().Output), NewLines(m.UI().Error)
	}
	ctx, s, done, err := Connect(ctx, inv, t, req.ContainerCommand, stdout, stderr)
	if err != nil {
		return 1, err
	}
	defer func() {
		if doneErr := done(); doneErr != nil {
			code, err = 1, errors.Join(err, doneErr)
		}
	}()
	code, err = containers.ExecContainer(ctx, req.ContainerCommand, s)
	switch {
	case ctx.Err() != nil:
		return 1, action.ErrInterrupted.Wrap(ctx.Err())
	case err != nil:
		return 1, fmt.Errorf("run the command in the container of machine %q: %w", m.Name(), err)
	}
	return code, nil
}

// Package dockerlogs implements "vgo docker-logs".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package dockerlogs

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/dockerexec"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo docker-logs [options] [name|id]"

const notCreated = "Container not created. Skipping."

// Command returns "vgo docker-logs".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:     "docker-logs",
		Synopsis: "outputs the logs from the Docker container",
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

// container is a machine whose logs can be read.
type container struct {
	machine *core.Machine
	logs    core.ContainerProvider
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("docker-logs", pflag.ContinueOnError)
	follow := project.Negatable(fs, "follow", false, "Continue streaming in log output")
	prefix := project.Negatable(fs, "prefix", true, "Prefix output with machine names")
	names, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	sel, err := project.Select(ctx, inv, registry, names, core.TargetOptions{})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	found, err := containers(ctx, sel.Machines)
	if err != nil {
		return 1, err
	}
	if len(found) == 0 {
		return 1, nil
	}

	// One container that is followed would keep the next one from ever being
	// read, so several are followed at the same time.
	together := follow.Value && len(found) > 1
	var write sync.Mutex
	read := func(c container) error {
		var out, errOut = inv.Stdout, inv.Stdout
		switch {
		case prefix.Value:
			out, errOut = dockerexec.NewLines(c.machine.UI().Output), dockerexec.NewLines(c.machine.UI().Output)
		case together:
			// Without names the lines of the machines still must not mix.
			line := func(text string) {
				write.Lock()
				defer write.Unlock()
				// There is nowhere to report a failed write.
				_, _ = io.WriteString(inv.Stdout, text+"\n")
			}
			out, errOut = dockerexec.NewLines(line), dockerexec.NewLines(line)
		}
		err := c.logs.ContainerLogs(ctx, follow.Value, core.Streams{Stdout: out, Stderr: errOut})
		for _, w := range []io.Writer{out, errOut} {
			if lines, ok := w.(*dockerexec.Lines); ok {
				lines.Flush()
			}
		}
		if err != nil {
			return fmt.Errorf("read the logs of the container of machine %q: %w", c.machine.Name(), err)
		}
		return nil
	}

	var failed atomic.Bool
	if together {
		var wg sync.WaitGroup
		for _, c := range found {
			wg.Go(func() {
				// Said at once: the others may go on for as long as they like.
				if err := read(c); err != nil && ctx.Err() == nil {
					c.machine.UI().Error(err.Error())
					failed.Store(true)
				}
			})
		}
		wg.Wait()
	} else {
		for _, c := range found {
			if ctx.Err() != nil {
				break
			}
			if err := read(c); err != nil && ctx.Err() == nil {
				return 1, err
			}
		}
	}
	switch {
	// Ctrl-C is how following ends: what the provider says about it is left out.
	case ctx.Err() != nil:
		return 1, action.ErrInterrupted.Wrap(ctx.Err())
	case failed.Load():
		return 1, nil
	}
	return 0, nil
}

// containers returns the machines that have logs, and says why not of the rest.
func containers(ctx context.Context, machines []*core.Machine) ([]container, error) {
	var found []container
	for _, m := range machines {
		logs, ok := m.Provider().(core.ContainerProvider)
		if !ok {
			m.UI().Output(dockerexec.NotDocker)
			continue
		}
		st, err := m.State(ctx)
		if err != nil {
			return nil, err //nolint:wrapcheck // already names the machine
		}
		if st.ID == core.StateNotCreated {
			m.UI().Output(notCreated)
			continue
		}
		found = append(found, container{m, logs})
	}
	return found, nil
}

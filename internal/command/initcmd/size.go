package initcmd

import (
	"context"
	"fmt"
	"strconv"

	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
)

// The size of a new machine when nothing else is said (ADR-038), and the
// numbers that can be asked for.
const (
	defaultCPUs     = 1
	defaultMemoryMB = 1024

	minMemoryMB = 128
	maxMemoryMB = 4 << 20
	maxCPUs     = 1024
)

// chooseSize fills in the size the new file gives the machine: what the flags
// say, else the default or what the box was made with if that is more, which a
// user at a terminal can change. Nothing is asked when the file goes to
// standard output or comes from a template of the user.
func chooseSize(ctx context.Context, inv *cli.Invocation, o *options) error {
	cpus, memory := defaultCPUs, defaultMemoryMB
	found, known := installedBox(inv, o.values)
	if known {
		boxCPUs, boxMemory, err := box.Hardware(found)
		if err != nil {
			inv.UI.Warn("Warning: the size of the box could not be read: " + err.Error())
		}
		cpus, memory = max(cpus, min(boxCPUs, maxCPUs)), max(memory, min(boxMemory, maxMemoryMB))
	}

	ask := o.output != "-" && o.template == "" && inv.UI.Interactive()
	if ask && (o.memory == 0 || o.cpus == 0) {
		inv.UI.Info("The size of the machine. Press Enter to keep the value shown.")
		if !known {
			inv.UI.Info("The box is not downloaded yet, so what it was made with is not known.")
		}
	}
	var err error
	switch {
	case o.memory != 0:
		memory = o.memory
	case ask:
		memory, err = askNumber(ctx, inv, "Memory in MB", memory, minMemoryMB, maxMemoryMB)
		if err != nil {
			return err
		}
	}
	switch {
	case o.cpus != 0:
		cpus = o.cpus
	case ask:
		cpus, err = askNumber(ctx, inv, "CPUs", cpus, 1, maxCPUs)
		if err != nil {
			return err
		}
	}
	o.values.CPUs, o.values.Memory = cpus, memory
	return nil
}

func askNumber(ctx context.Context, inv *cli.Invocation, what string, keep, least, most int) (int, error) {
	const attempts = 3
	for range attempts {
		answer, err := project.Ask(ctx, inv.Interrupt, inv.UI, fmt.Sprintf("%s [%d]: ", what, keep))
		if err != nil {
			return 0, err //nolint:wrapcheck // already a message for the user
		}
		if answer == "" {
			return keep, nil
		}
		if n, err := strconv.Atoi(answer); err == nil && n >= least && n <= most {
			return n, nil
		}
		inv.UI.Warn(fmt.Sprintf("Give a number from %d to %d.", least, most))
	}
	return 0, errValue.With("what", what).With("reason", "no number was given")
}

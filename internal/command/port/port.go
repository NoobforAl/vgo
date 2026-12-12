// Package port implements "vgo port".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package port

import (
	"context"
	"fmt"
	"strconv"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo port [options] [name|id]"

const (
	details = "The forwarded ports for the machine are listed below. Please note that\n" +
		"these values may differ from values configured in the Vagrantfile if the\n" +
		"provider supports automatic port collision detection and resolution."
	noPorts = "The provider reported there are no forwarded ports for this virtual\n" +
		"machine. This can be caused if there are no ports specified in the\n" +
		"Vagrantfile or if the virtual machine is not currently running. Please\n" +
		"check that the virtual machine is running and try again."
	unsupported = "The %s provider does not support listing forwarded ports. This is\n" +
		"most likely a limitation of the provider and not a bug in vgo."
	noMatch = "The guest is not currently mapping port %s to the host machine. Is\n" +
		"the port configured in the Vagrantfile? You may need to run `vgo reload`\n" +
		"if changes were made to the port configuration in the Vagrantfile."
)

// Command returns "vgo port".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:     "port",
		Synopsis: "displays information about guest port mappings",
		Primary:  true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("port", pflag.ContinueOnError)
	guest := fs.String("guest", "", "Output the host port that maps to the given guest port")
	names, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	sel, err := project.Select(ctx, inv, registry, names, core.TargetOptions{Single: true})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if err = sel.Validate(inv.UI); err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	// Single gives exactly one machine.
	m := sel.Machines[0]
	lister, ok := m.Provider().(core.PortLister)
	if !ok {
		inv.UI.Error(fmt.Sprintf(unsupported, m.ProviderName()))
		return 1, nil
	}
	ports, err := forwarded(ctx, m, lister)
	if err != nil {
		return 1, err
	}
	switch {
	case len(ports) == 0:
		inv.UI.Info(noPorts)
		return 0, nil
	case fs.Changed("guest"):
		return single(inv, ports, *guest), nil
	}
	inv.UI.Info(details)
	inv.UI.Info("")
	for _, p := range ports {
		inv.UI.Info(fmt.Sprintf("%6d (guest) => %d (host)", p.Guest, p.Host))
		m.UI().Machine("forwarded_port", strconv.Itoa(p.Guest), strconv.Itoa(p.Host))
	}
	return 0, nil
}

// forwarded returns the ports that reach the machine now: none unless it runs,
// whatever rules its provider keeps for later.
func forwarded(ctx context.Context, m *core.Machine, lister core.PortLister) ([]core.ForwardedPort, error) {
	st, err := m.State(ctx)
	if err != nil || st.ID != project.Running {
		return nil, err //nolint:wrapcheck // already names the machine
	}
	ports, err := lister.ForwardedPorts(ctx)
	if err != nil {
		return nil, fmt.Errorf("find the forwarded ports of machine %q: %w", m.Name(), err)
	}
	return ports, nil
}

// single prints the host port of one guest port, for scripts.
func single(inv *cli.Invocation, ports []core.ForwardedPort, guest string) int {
	for _, p := range ports {
		if strconv.Itoa(p.Guest) == guest {
			inv.UI.Info(strconv.Itoa(p.Host))
			return 0
		}
	}
	inv.UI.Error(fmt.Sprintf(noMatch, guest))
	return 1
}

// Package rdp implements "vgo rdp". The remote desktop protocol is not spoken
// by vgo: it starts the Remote Desktop client of Windows, mstsc.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package rdp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
)

const usage = "Usage: vgo rdp [options] [name|id] [-- extra args for mstsc]"

var (
	errUndetected = apperr.New("rdp_undetected",
		"vgo could not find the remote desktop of the machine '%{name}': nothing\n"+
			"forwards a port of this computer to its port %{port} (config.rdp.search_port).\n"+
			"Forward it and run \"vgo reload\":\n\n"+
			"  config.vm.network \"forwarded_port\", guest: %{port}, host: 33389, id: \"rdp\", auto_correct: true").
		WithClass("VagrantPlugins::CommandRDP::Errors::RDPUndetected")
	errHostUnsupported = apperr.New(apperr.CodeNotImplemented,
		"vgo starts a remote desktop client on Windows only. Connect your own to\n"+
			"%{address} as %{username}.").
		WithClass("VagrantPlugins::CommandRDP::Errors::HostUnsupported")
	errNoClient = apperr.New("rdp_client_not_found",
		"\"mstsc\", the Remote Desktop client of Windows, was not found in the PATH.")
	errNotReady = apperr.New("rdp_machine_not_ready",
		"The machine '%{name}' does not answer.")
)

// Command returns "vgo rdp". connect reaches machines that are not reached with
// WinRM.
func Command(registry core.Registry, connect project.Connector) cli.Command {
	return cli.Command{
		Name:     "rdp",
		Synopsis: "connects to machine via RDP",
		Primary:  true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry, connect)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry, connect project.Connector) (int, error) {
	own := *inv
	var extra []string
	if i := slices.Index(inv.Args, "--"); i >= 0 {
		own.Args, extra = inv.Args[:i], slices.Clone(inv.Args[i+1:])
	}
	fs := pflag.NewFlagSet("rdp", pflag.ContinueOnError)
	names, done, err := own.Parse(fs, usage)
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
	// Single gives exactly one machine.
	m := sel.Machines[0]
	if down := project.RequireRunning(ctx, m); down != nil {
		return 1, down //nolint:wrapcheck // already a message for the user
	}
	if silent := ready(ctx, inv, m, connect); silent != nil {
		return 1, silent
	}

	m.UI().Output("Detecting RDP info...")
	info, err := project.RDPInfo(ctx, inv, m)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if info.Port == 0 {
		return 1, errUndetected.With("name", m.Name()).With("port", m.Config().RDP.SearchPort.V)
	}
	address := net.JoinHostPort(info.Host, strconv.Itoa(info.Port))
	m.UI().Detail("Address: " + address)
	m.UI().Detail("Username: " + info.Username)
	if inv.Platform.OS != "windows" {
		return 1, errHostUnsupported.With("address", address).With("username", info.Username)
	}
	return start(ctx, inv, m, info, address, extra)
}

// ready refuses a machine that does not answer, as Vagrant does.
func ready(ctx context.Context, inv *cli.Invocation, m *core.Machine, connect project.Connector) (err error) {
	c, err := project.Connect(inv, m, connect)
	if err != nil {
		return err //nolint:wrapcheck // already names the machine
	}
	defer func() {
		if closeErr := c.Close(); err == nil && closeErr != nil {
			err = fmt.Errorf("close the connection to machine %q: %w", m.Name(), closeErr)
		}
	}()
	answers, err := c.Ready(ctx)
	if err != nil {
		return err //nolint:wrapcheck // the communicator says what failed
	}
	if !answers {
		return errNotReady.With("name", m.Name())
	}
	return nil
}

// start gives Windows the password, as Vagrant does, and opens the client.
func start(ctx context.Context, inv *cli.Invocation, m *core.Machine,
	info project.RDP, address string, extra []string,
) (int, error) {
	client, err := inv.Runner.LookPath("mstsc")
	if err != nil {
		return 1, errNoClient.Wrap(err)
	}
	if info.Password != "" {
		if err := remember(ctx, inv, info, address); err != nil {
			m.UI().Warn("The password could not be given to Windows, so Remote Desktop asks for it: " +
				inv.Scrubber.Scrub(err.Error()))
		} else {
			m.UI().Detail("Windows now keeps the password for " + address + "; to remove it:\n" +
				"  cmdkey /delete:" + address)
		}
	}
	m.UI().Success("Starting the remote desktop client. If the connection fails, check that remote\n" +
		"desktop is turned on in the machine (it is off by default on Windows) and\n" +
		"that its firewall allows it.")
	if _, err := inv.Runner.Run(ctx, process.Command{
		Path: client, Args: append(extra, "/v:"+address), Detach: true,
	}); err != nil {
		return 1, fmt.Errorf("start the remote desktop client: %w", err)
	}
	return 0, nil
}

// remember stores the login in the Credential Manager of Windows. The password
// is on the command line of cmdkey for the moment it runs: it takes it no other
// way.
func remember(ctx context.Context, inv *cli.Invocation, info project.RDP, address string) error {
	cmdkey, err := inv.Runner.LookPath("cmdkey")
	if err != nil {
		return fmt.Errorf("find cmdkey: %w", err)
	}
	result, err := inv.Runner.Run(ctx, process.Command{
		Path: cmdkey, Args: []string{"/add:" + address, "/user:" + info.Username, "/pass:" + info.Password},
	})
	if err != nil {
		return fmt.Errorf("run cmdkey: %w", err)
	}
	if result.ExitCode != 0 {
		return errors.New("cmdkey ended with status " + strconv.Itoa(result.ExitCode))
	}
	return nil
}

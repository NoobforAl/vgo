// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package project

import (
	"context"
	"errors"
	"fmt"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/core"
)

// Errors about a machine that has to be up.
var (
	ErrVMNotCreated = apperr.New("vm_not_created",
		"VM must be created before running this command. Run `vgo up` first.").
		WithClass("Vagrant::Errors::VMNotCreatedError")
	ErrVMNotRunning = apperr.New("vm_not_running",
		"VM must be running to open SSH connection. Run `vgo up`\n"+
			"to start the virtual machine.").
		WithClass("Vagrant::Errors::VMNotRunningError")
)

// Connector makes the communicator of a machine, such as ssh.Connect.
type Connector func(core.MachineContext,
	func(context.Context) (*core.SSHInfo, error)) (core.Communicator, error)

// GuestDetector finds the system in a machine, such as guest.Detect.
type GuestDetector func(ctx context.Context, c core.Communicator, configured string) (core.Guest, error)

// Connect returns the communicator of a machine. It does not connect yet.
func Connect(inv *cli.Invocation, m *core.Machine, connect Connector) (core.Communicator, error) {
	c, err := connect(m, func(ctx context.Context) (*core.SSHInfo, error) {
		info, err := SSHInfo(ctx, inv.Platform, m)
		if errors.Is(err, ErrSSHNotReady) {
			return nil, nil //nolint:nilnil // how a communicator hears "not yet"
		}
		return info, err
	})
	if err != nil {
		return nil, fmt.Errorf("set up the connection to machine %q: %w", m.Name(), err)
	}
	return c, nil
}

// FolderTarget is what setting up the synced folders of a running machine
// needs.
func FolderTarget(ctx context.Context, inv *cli.Invocation, m *core.Machine,
	c core.Communicator, detect GuestDetector,
) (core.FolderTarget, error) {
	guest, err := detect(ctx, c, m.Config().VM.Guest.V)
	if err != nil {
		return core.FolderTarget{}, fmt.Errorf("detect the guest system of machine %q: %w", m.Name(), err)
	}
	info, err := SSHInfo(ctx, inv.Platform, m)
	if err != nil {
		return core.FolderTarget{}, err
	}
	return core.FolderTarget{Machine: m, Communicator: c, Guest: guest, SSH: info}, nil
}

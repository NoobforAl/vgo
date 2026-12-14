// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/trigger"
)

// ScriptRunner is a Provider that can run a shell provisioner in its running
// machine outside an action, as the run_remote of a trigger does.
type ScriptRunner interface {
	RunScript(ctx context.Context, script *config.Provisioner) error
}

// ScriptAccess is what a provider reaches its machine with, to implement
// ScriptRunner.
type ScriptAccess struct {
	Connect     func(MachineContext, func(context.Context) (*SSHInfo, error)) (Communicator, error)
	SSHInfo     func(context.Context) (*SSHInfo, error)
	DetectGuest func(ctx context.Context, c Communicator, configured string) (Guest, error)
	// Provisioning runs the script, as it runs a shell provisioner.
	Provisioning Provisioning
}

// Run runs script in the running machine m. It records nothing about the
// machine.
func (a ScriptAccess) Run(ctx context.Context, m MachineContext, script *config.Provisioner) (err error) {
	if a.Connect == nil || a.DetectGuest == nil || a.Provisioning == nil {
		return fmt.Errorf("run a script in machine %q: the provider was built without what it needs", m.Name())
	}
	c, err := a.Connect(m, a.SSHInfo)
	if err != nil {
		return fmt.Errorf("set up the connection to the machine: %w", err)
	}
	defer func() {
		if closeErr := c.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close the connection to the machine: %w", closeErr))
		}
	}()
	guest, err := a.DetectGuest(ctx, c, m.Config().VM.Guest.V)
	if err != nil {
		return fmt.Errorf("detect the guest system: %w", err)
	}

	// Provisioning records that it ran in the data directory of the machine. A
	// script of a trigger must not make "up" think the machine was provisioned,
	// so it gets a directory that is thrown away.
	dir, err := os.MkdirTemp("", "vgo-trigger-*")
	if err != nil {
		return fmt.Errorf("make a directory for the script: %w", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("remove the directory of the script: %w", removeErr))
		}
	}()
	project, err := state.NewProject(platform.Platform{
		LookupEnv: func(string) (string, bool) { return "", false },
	}, dir)
	if err != nil {
		return err //nolint:wrapcheck // already names the directory
	}
	data, err := project.Machine(m.Name(), m.ProviderName())
	if err != nil {
		return err //nolint:wrapcheck // already names the machine
	}
	only := *m.Config()
	only.VM.Provisioners = []*config.Provisioner{script}

	return a.Provisioning.Run(ctx, ProvisionTarget{ //nolint:wrapcheck // says what failed
		Machine:      scriptMachine{MachineContext: m, config: &only, data: data},
		Communicator: c, Guest: guest,
	}, ProvisionRequest{Mode: ProvisionForced})
}

// scriptMachine is a machine whose only provisioner is the script of a trigger.
type scriptMachine struct {
	MachineContext
	config *config.Config
	data   *state.Machine
}

func (m scriptMachine) Config() *config.Config { return m.config }
func (m scriptMachine) Data() *state.Machine   { return m.data }

// fireTriggers runs the triggers of the machine before or after an action.
func (m *Machine) fireTriggers(ctx context.Context, stage trigger.Stage, name action.Name) error {
	target := trigger.Machine{
		Name: m.name, Root: m.ProjectDir(), UI: m.ui,
		State: func(ctx context.Context) (string, error) {
			st, err := m.impl.State(ctx)
			return string(st.ID), err //nolint:wrapcheck // the caller names the machine
		},
	}
	if runner, ok := m.impl.(ScriptRunner); ok {
		target.Script = runner.RunScript
	}
	executor := trigger.Executor{
		Runner: m.env.opts.Runner, Platform: m.env.opts.Platform, Interrupt: m.env.opts.Interrupt,
	}
	return executor.Fire(ctx, stage, name, m.Config().Trigger, target) //nolint:wrapcheck // already a message for the user
}

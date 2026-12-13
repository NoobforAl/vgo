package fakes

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

// StepRun is the step of "run_command" of a fake container provider.
const StepRun = "fake.run"

// Containers is what the containers of a fake container provider do, and what
// they were asked. The zero value is ready to use: programs write nothing and
// end with the status 0.
type Containers struct {
	// Program is what a program in a container does, whether it is run beside
	// the machine or in it.
	Program func(ctx context.Context, machine string, c core.ContainerCommand, s core.Streams) (int, error)
	// Logs is what reading the logs does.
	Logs func(ctx context.Context, machine string, follow bool, s core.Streams) error

	mu    sync.Mutex
	calls []ContainerCall
}

// ContainerCall is one thing a container was asked.
type ContainerCall struct {
	// Kind is "exec", "logs" or "run".
	Kind, Machine string
	// Command is what "exec" and "run" were given.
	Command core.ContainerCommand
	// Input says that standard input was given.
	Input bool
	// Remove is that of a "run", Follow that of "logs".
	Remove, Follow bool
}

// Calls returns what the containers were asked, in order.
func (c *Containers) Calls() []ContainerCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.calls)
}

func (c *Containers) record(call ContainerCall) {
	c.mu.Lock()
	defer c.mu.Unlock()
	call.Command.Command = slices.Clone(call.Command.Command)
	c.calls = append(c.calls, call)
}

func (c *Containers) program(ctx context.Context, machine string, cmd core.ContainerCommand, s core.Streams) (int, error) {
	if c.Program == nil {
		return 0, nil
	}
	return c.Program(ctx, machine, cmd, s)
}

// ContainerDescriptor describes a provider of this world whose machines are
// containers, as c says.
func (w *World) ContainerDescriptor(name string, c *Containers) core.ProviderDescriptor {
	d := w.Descriptor(name)
	d.New = func(m core.MachineContext) (core.Provider, error) {
		return &containerProvider{provider: &provider{world: w, m: m}, containers: c}, nil
	}
	return d
}

type containerProvider struct {
	*provider
	containers *Containers
}

var _ core.ContainerProvider = (*containerProvider)(nil)

// ExecContainer implements core.ContainerProvider.
func (p *containerProvider) ExecContainer(ctx context.Context, cmd core.ContainerCommand, s core.Streams) (int, error) {
	p.containers.record(ContainerCall{Kind: "exec", Machine: p.m.Name(), Command: cmd, Input: s.Stdin != nil})
	return p.containers.program(ctx, p.m.Name(), cmd, s)
}

// ContainerLogs implements core.ContainerProvider.
func (p *containerProvider) ContainerLogs(ctx context.Context, follow bool, s core.Streams) error {
	p.containers.record(ContainerCall{Kind: "logs", Machine: p.m.Name(), Follow: follow, Input: s.Stdin != nil})
	if p.containers.Logs == nil {
		return nil
	}
	return p.containers.Logs(ctx, p.m.Name(), follow, s)
}

// Action adds "run_command" to the actions of the fake provider.
func (p *containerProvider) Action(name action.Name) (action.Chain, bool) {
	if name != "run_command" {
		return p.provider.Action(name)
	}
	step := action.Step{ID: StepRun, New: func() action.Middleware { return &runStep{p} }}
	return action.Chain{step}, true
}

type runStep struct{ p *containerProvider }

func (s *runStep) Call(ctx context.Context, r *action.Run, next action.Next) error {
	req, ok := core.ContainerRunKey.Get(r)
	if !ok {
		return errors.New("fake step: the run has no container request")
	}
	machine := s.p.m.Name()
	s.p.containers.record(ContainerCall{
		Kind: "run", Machine: machine, Command: req.ContainerCommand,
		Input: req.Streams.Stdin != nil, Remove: req.Remove,
	})
	code, err := s.p.containers.program(ctx, machine, req.ContainerCommand, req.Streams)
	if err != nil {
		return err
	}
	if !req.Detach {
		req.ExitCode = code
	}
	return next(ctx)
}

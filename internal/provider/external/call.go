package external

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// link is one running plugin.
type link struct {
	Plugin
	stop func() error
	once sync.Once
}

// launch runs the plugin of a provider. It goes on when ctx ends.
func (b *backend) launch(ctx context.Context) (*link, error) {
	life, end := context.WithCancel(context.WithoutCancel(ctx))
	// Only the start is given up with ctx.
	arrived := context.AfterFunc(ctx, end)
	log := func(line string) { b.Log("[" + b.kind.Plugin + "] " + line) }
	p, stop, err := b.Start(life, b.kind.Type, log)
	arrived()
	if err != nil {
		end()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("start the plugin %q: %w", b.kind.Plugin, ctx.Err())
		}
		return nil, b.failed("start", err)
	}
	l := &link{Plugin: p, stop: func() error { defer end(); return stop() }}
	b.Providers.mu.Lock()
	defer b.Providers.mu.Unlock()
	b.open[l] = struct{}{}
	return l, nil
}

// end stops a plugin, by force if it does not leave. Nothing of it goes on
// after that. How it left changes nothing for vgo.
func (ps *Providers) end(l *link) {
	l.once.Do(func() { _ = l.stop() })
	ps.mu.Lock()
	defer ps.mu.Unlock()
	delete(ps.open, l)
}

// Close ends the plugins that still run.
func (ps *Providers) Close() {
	ps.mu.Lock()
	var left []*link
	for l := range ps.open {
		left = append(left, l)
	}
	ps.mu.Unlock()
	var all sync.WaitGroup
	for _, l := range left {
		all.Go(func() { ps.end(l) })
	}
	all.Wait()
}

// usable asks the plugin whether the provider works on this computer.
func (b *backend) usable(ctx context.Context) error {
	l, err := b.launch(ctx)
	if err != nil {
		return err
	}
	limited, cancel := context.WithTimeout(ctx, b.ask)
	defer cancel()
	if err := l.Usable(limited); err != nil {
		b.end(l)
		return b.explain(ctx, limited, "say whether it can be used", err)
	}
	b.mu.Lock()
	old := b.spare
	b.spare = l
	b.mu.Unlock()
	if old != nil {
		b.end(old)
	}
	return nil
}

func (b *backend) takeSpare() *link {
	b.mu.Lock()
	defer b.mu.Unlock()
	l := b.spare
	b.spare = nil
	return l
}

func gone(l *link) bool {
	select {
	case <-l.Done():
		return true
	default:
		return false
	}
}

// connected returns the plugin of this machine and starts it if it does not run,
// also after it crashed.
func (p *provider) connected(ctx context.Context) (*link, error) {
	p.linkMu.Lock()
	defer p.linkMu.Unlock()
	if p.link == nil {
		p.link = p.takeSpare()
	}
	if p.link != nil && !gone(p.link) {
		return p.link, nil
	}
	if p.link != nil {
		p.end(p.link)
		p.link = nil
	}
	l, err := p.launch(ctx)
	if err != nil {
		return nil, err
	}
	p.link = l
	return l, nil
}

// drop ends a plugin that crashed or does not listen. The next call starts it
// again.
func (p *provider) drop(l *link) {
	p.linkMu.Lock()
	defer p.linkMu.Unlock()
	p.end(l)
	if p.link == l {
		p.link = nil
	}
}

// linked reports whether the plugin of the machine runs.
func (p *provider) linked() bool {
	p.linkMu.Lock()
	defer p.linkMu.Unlock()
	return p.link != nil && !gone(p.link)
}

// effort is how much time a call to a plugin gets.
type effort int

const (
	// question is a call that changes nothing and is answered soon.
	question effort = iota
	// labour may take long, but a plugin that says nothing for a while is taken
	// to hang.
	labour
)

// call asks the plugin for something about the machine. what completes "the
// plugin could not ...". prepare, if any, changes the machine the plugin sees.
//
// A plugin that crashes, or does not stop when it is told to, has ended when
// call returns, so nothing it does can come after what vgo does next.
func (p *provider) call(ctx context.Context, e effort, what string, prepare func(*machine),
	do func(ctx context.Context, x Plugin, m *machine) error,
) error {
	l, err := p.connected(ctx)
	if err != nil {
		return err
	}
	limited, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	limit := p.ask
	if e == labour {
		limit = p.work
	}
	timer := time.AfterFunc(limit, func() { cancel(errSilent) })
	defer timer.Stop()

	m := p.view()
	if e == labour {
		m.heard = func() { timer.Reset(limit) }
	}
	if prepare != nil {
		prepare(m)
	}
	if err = do(limited, l, m); err == nil {
		return nil
	}
	if errors.Is(err, pluginproto.ErrClosed) || errors.Is(err, pluginproto.ErrUnanswered) {
		p.drop(l)
	}
	return p.explain(ctx, limited, what, err)
}

var errSilent = errors.New("it did not answer in time")

// explain says why a call failed. limited is the context the call had, and ctx
// the one of the caller.
func (b *backend) explain(ctx, limited context.Context, what string, err error) error {
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("plugin %q: %w", b.kind.Plugin, ctx.Err())
	case errors.Is(err, pluginproto.ErrClosed):
		return b.failed(what, errors.New("it ended in the middle of the call"))
	case limited.Err() != nil:
		return b.failed(what, errSilent)
	}
	return b.failed(what, err)
}

func (b *backend) failed(what string, err error) error {
	return ErrPlugin.With("plugin", b.kind.Plugin).With("provider", b.kind.Type).
		With("what", what).With("reason", err.Error())
}

func (b *backend) badAnswer(what string) error {
	return ErrAnswer.With("plugin", b.kind.Plugin).With("provider", b.kind.Type).With("what", what)
}

// machine is what the plugin sees of the machine during one call.
type machine struct {
	name, id, project, data string
	settings                sdk.Values
	ports                   []sdk.ForwardedPort
	box                     *sdk.Box
	say                     func(string)
	heard                   func() // the plugin is alive
	created                 func(ctx context.Context, id string) error
}

var _ sdk.ProviderMachine = (*machine)(nil)

func (p *provider) view() *machine {
	cfg := p.m.Config()
	return &machine{
		name: p.m.Name(), id: p.m.ID(), project: p.m.ProjectDir(), data: p.m.Data().Dir(),
		settings: sdk.Values(cfg.VM.ProviderSettings), ports: wantedPorts(cfg), say: p.m.UI().Detail,
	}
}

func (m *machine) Name() string               { return m.name }
func (m *machine) ID() string                 { return m.id }
func (m *machine) ProjectDir() string         { return m.project }
func (m *machine) DataDir() string            { return m.data }
func (m *machine) Settings() sdk.Values       { return m.settings }
func (m *machine) Ports() []sdk.ForwardedPort { return m.ports }
func (m *machine) Box() *sdk.Box              { return m.box }

func (m *machine) Output(msg string) {
	if m.heard != nil {
		m.heard()
	}
	m.say(msg)
}

func (m *machine) Created(ctx context.Context, id string) error {
	if m.created == nil {
		return errors.New("only Create may give a machine its ID")
	}
	return m.created(ctx, id)
}

// wantedPorts are the forwarded ports that a file asks for. The one vgo adds for
// SSH by itself is not among them: the plugin says how SSH is reached.
func wantedPorts(cfg *config.Config) []sdk.ForwardedPort {
	var out []sdk.ForwardedPort
	for _, n := range cfg.VM.Networks {
		if n.Type != config.ForwardedPort || n.Disabled.V || n.Pos.File == "" {
			continue
		}
		out = append(out, sdk.ForwardedPort{
			Guest: n.Guest.V, Host: n.Host.V, HostIP: n.HostIP.V, Protocol: n.Protocol.Or("tcp"),
			AutoCorrect: n.AutoCorrect.V,
		})
	}
	return out
}

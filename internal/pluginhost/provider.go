package pluginhost

import (
	"context"
	"errors"

	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// Provider is a provider that a plugin carries out. It has the methods of every
// optional interface; pluginproto.Provider says which of them the plugin can
// answer. The errors are the plugin's own words, or match pluginproto.ErrClosed
// when the plugin is gone.
type Provider struct {
	c    *Client
	kind string
}

var (
	_ sdk.Provider      = (*Provider)(nil)
	_ sdk.Suspender     = (*Provider)(nil)
	_ sdk.Snapshotter   = (*Provider)(nil)
	_ sdk.PortForwarder = (*Provider)(nil)
)

// Provider returns the provider of the type.
func (c *Client) Provider(kind string) *Provider { return &Provider{c: c, kind: kind} }

// Done is closed when the plugin is gone.
func (p *Provider) Done() <-chan struct{} { return p.c.Done() }

// providerMachine is a machine a provider works on, among the machines that a
// plugin can name. Its guest cannot be reached: it may not even be there.
type providerMachine struct{ sdk.ProviderMachine }

var errNoGuest = errors.New("a provider cannot reach into the machine")

func (providerMachine) Provider() string { return "" }

func (providerMachine) Execute(context.Context, sdk.GuestCommand) (int, error) {
	return 0, errNoGuest
}

func (providerMachine) Upload(context.Context, string, string) error { return errNoGuest }

// call asks the plugin about a machine. A nil machine is for "usable".
func (p *Provider) call(ctx context.Context, method string, m sdk.ProviderMachine, params pluginproto.ProviderParams, result any) error {
	params.Type = p.kind
	if m != nil {
		handle := p.c.register(providerMachine{m}).Handle
		defer p.c.forget(handle)
		params.Machine = pluginproto.ProviderMachine{
			Handle: handle, Name: m.Name(), ID: m.ID(), ProjectDir: m.ProjectDir(), DataDir: m.DataDir(),
			Settings: pluginproto.Settings(m.Settings()),
		}
		if box := m.Box(); box != nil {
			wire := pluginproto.Box(*box)
			params.Machine.Box = &wire
		}
		for _, port := range m.Ports() {
			params.Machine.Ports = append(params.Machine.Ports, pluginproto.ForwardedPort(port))
		}
	}
	return p.c.peer.Call(ctx, method, params, result) //nolint:wrapcheck // the caller names the provider
}

func (p *Provider) do(ctx context.Context, method string, m sdk.ProviderMachine) error {
	return p.call(ctx, method, m, pluginproto.ProviderParams{}, nil)
}

// Usable implements sdk.Provider.
func (p *Provider) Usable(ctx context.Context) error {
	return p.do(ctx, pluginproto.MethodProviderUsable, nil)
}

// Check implements sdk.Provider.
func (p *Provider) Check(ctx context.Context, m sdk.ProviderMachine) error {
	return p.do(ctx, pluginproto.MethodProviderCheck, m)
}

// State implements sdk.Provider.
func (p *Provider) State(ctx context.Context, m sdk.ProviderMachine) (sdk.MachineState, error) {
	var got pluginproto.StateResult
	err := p.call(ctx, pluginproto.MethodProviderState, m, pluginproto.ProviderParams{}, &got)
	return sdk.MachineState(got.State), err
}

// Create implements sdk.Provider.
func (p *Provider) Create(ctx context.Context, m sdk.ProviderMachine) error {
	return p.do(ctx, pluginproto.MethodProviderCreate, m)
}

// Start implements sdk.Provider.
func (p *Provider) Start(ctx context.Context, m sdk.ProviderMachine) error {
	return p.do(ctx, pluginproto.MethodProviderStart, m)
}

// Halt implements sdk.Provider.
func (p *Provider) Halt(ctx context.Context, m sdk.ProviderMachine, force bool) error {
	return p.call(ctx, pluginproto.MethodProviderHalt, m, pluginproto.ProviderParams{Force: force}, nil)
}

// Destroy implements sdk.Provider.
func (p *Provider) Destroy(ctx context.Context, m sdk.ProviderMachine) error {
	return p.do(ctx, pluginproto.MethodProviderDestroy, m)
}

// SSHInfo implements sdk.Provider.
func (p *Provider) SSHInfo(ctx context.Context, m sdk.ProviderMachine) (*sdk.SSHInfo, error) {
	var got pluginproto.SSHInfoResult
	err := p.call(ctx, pluginproto.MethodProviderSSHInfo, m, pluginproto.ProviderParams{}, &got)
	if err != nil || !got.Known {
		return nil, err
	}
	return &sdk.SSHInfo{
		Host: got.Host, Port: got.Port, Username: got.Username, PrivateKeyPaths: got.PrivateKeyPaths,
	}, nil
}

// Suspend implements sdk.Suspender.
func (p *Provider) Suspend(ctx context.Context, m sdk.ProviderMachine) error {
	return p.do(ctx, pluginproto.MethodProviderSuspend, m)
}

// Resume implements sdk.Suspender.
func (p *Provider) Resume(ctx context.Context, m sdk.ProviderMachine) error {
	return p.do(ctx, pluginproto.MethodProviderResume, m)
}

// ForwardedPorts implements sdk.PortForwarder.
func (p *Provider) ForwardedPorts(ctx context.Context, m sdk.ProviderMachine) ([]sdk.ForwardedPort, error) {
	var got pluginproto.PortsResult
	if err := p.call(ctx, pluginproto.MethodProviderPorts, m, pluginproto.ProviderParams{}, &got); err != nil {
		return nil, err
	}
	var out []sdk.ForwardedPort
	for _, port := range got.Ports {
		out = append(out, sdk.ForwardedPort(port))
	}
	return out, nil
}

// Snapshots implements sdk.Snapshotter.
func (p *Provider) Snapshots(ctx context.Context, m sdk.ProviderMachine) ([]string, error) {
	var got pluginproto.SnapshotsResult
	err := p.call(ctx, pluginproto.MethodSnapshotList, m, pluginproto.ProviderParams{}, &got)
	return got.Names, err
}

func (p *Provider) snapshot(ctx context.Context, method string, m sdk.ProviderMachine, name string) error {
	return p.call(ctx, method, m, pluginproto.ProviderParams{Snapshot: name}, nil)
}

// SaveSnapshot implements sdk.Snapshotter.
func (p *Provider) SaveSnapshot(ctx context.Context, m sdk.ProviderMachine, name string) error {
	return p.snapshot(ctx, pluginproto.MethodSnapshotSave, m, name)
}

// RestoreSnapshot implements sdk.Snapshotter.
func (p *Provider) RestoreSnapshot(ctx context.Context, m sdk.ProviderMachine, name string) error {
	return p.snapshot(ctx, pluginproto.MethodSnapshotRestore, m, name)
}

// DeleteSnapshot implements sdk.Snapshotter.
func (p *Provider) DeleteSnapshot(ctx context.Context, m sdk.ProviderMachine, name string) error {
	return p.snapshot(ctx, pluginproto.MethodSnapshotDelete, m, name)
}

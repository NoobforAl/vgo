package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/NoobforAl/vgo/internal/pluginproto"
)

// describeProvider says what a provider can do.
func describeProvider(f ProviderFactory) (pluginproto.Provider, error) {
	d := pluginproto.Provider{Type: f.Type, BoxFormats: slices.Clone(f.BoxFormats)}
	if f.New == nil {
		return d, fmt.Errorf("the provider %q has no New function", f.Type)
	}
	made := f.New()
	if made == nil {
		return d, fmt.Errorf("the New function of the provider %q returned nil", f.Type)
	}
	for _, format := range f.BoxFormats {
		if !pluginproto.ValidName(format) {
			return d, fmt.Errorf("the box format %q of the provider %q is not allowed", format, f.Type)
		}
	}
	_, d.Suspend = made.(Suspender)
	_, d.Snapshots = made.(Snapshotter)
	_, d.Ports = made.(PortForwarder)
	return d, nil
}

// provider answers the calls to a provider. The errors are the plugin's own
// words.
func (s *server) provider(ctx context.Context, method string, data json.RawMessage) (any, error) {
	p, err := params[pluginproto.ProviderParams](data)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(s.plugin.Providers, func(f ProviderFactory) bool { return f.Type == p.Type })
	if i < 0 {
		return nil, fmt.Errorf("the plugin has no provider %q", p.Type)
	}
	made := s.plugin.Providers[i].New()
	m := s.providerMachine(ctx, p.Machine)

	switch method {
	case pluginproto.MethodProviderUsable:
		return nil, made.Usable(ctx) //nolint:wrapcheck // the plugin's own words
	case pluginproto.MethodProviderCheck:
		return nil, made.Check(ctx, m) //nolint:wrapcheck // the plugin's own words
	case pluginproto.MethodProviderState:
		state, err := made.State(ctx, m)
		return pluginproto.StateResult{State: string(state)}, err //nolint:wrapcheck // the plugin's own words
	case pluginproto.MethodProviderCreate:
		return nil, made.Create(ctx, m) //nolint:wrapcheck // the plugin's own words
	case pluginproto.MethodProviderStart:
		return nil, made.Start(ctx, m) //nolint:wrapcheck // the plugin's own words
	case pluginproto.MethodProviderHalt:
		return nil, made.Halt(ctx, m, p.Force) //nolint:wrapcheck // the plugin's own words
	case pluginproto.MethodProviderDestroy:
		return nil, made.Destroy(ctx, m) //nolint:wrapcheck // the plugin's own words
	case pluginproto.MethodProviderSSHInfo:
		info, err := made.SSHInfo(ctx, m)
		if err != nil || info == nil {
			return pluginproto.SSHInfoResult{}, err //nolint:wrapcheck // the plugin's own words
		}
		return pluginproto.SSHInfoResult{
			Known: true, Host: info.Host, Port: info.Port, Username: info.Username,
			PrivateKeyPaths: info.PrivateKeyPaths,
		}, nil
	}
	return optional(ctx, made, m, method, p)
}

// optional answers the calls that not every provider takes.
func optional(ctx context.Context, made Provider, m ProviderMachine, method string, p pluginproto.ProviderParams) (any, error) {
	missing := func(what string) error { return fmt.Errorf("the provider %q has no %s", p.Type, what) }
	switch method {
	case pluginproto.MethodProviderSuspend, pluginproto.MethodProviderResume:
		can, ok := made.(Suspender)
		if !ok {
			return nil, missing("suspend")
		}
		if method == pluginproto.MethodProviderSuspend {
			return nil, can.Suspend(ctx, m) //nolint:wrapcheck // the plugin's own words
		}
		return nil, can.Resume(ctx, m) //nolint:wrapcheck // the plugin's own words
	case pluginproto.MethodProviderPorts:
		can, ok := made.(PortForwarder)
		if !ok {
			return nil, missing("forwarded ports")
		}
		ports, err := can.ForwardedPorts(ctx, m)
		result := pluginproto.PortsResult{}
		for _, port := range ports {
			result.Ports = append(result.Ports, pluginproto.ForwardedPort(port))
		}
		return result, err //nolint:wrapcheck // the plugin's own words
	}
	can, ok := made.(Snapshotter)
	if !ok {
		return nil, missing("snapshots")
	}
	switch method {
	case pluginproto.MethodSnapshotList:
		names, err := can.Snapshots(ctx, m)
		return pluginproto.SnapshotsResult{Names: names}, err //nolint:wrapcheck // the plugin's own words
	case pluginproto.MethodSnapshotSave:
		return nil, can.SaveSnapshot(ctx, m, p.Snapshot) //nolint:wrapcheck // the plugin's own words
	case pluginproto.MethodSnapshotRestore:
		return nil, can.RestoreSnapshot(ctx, m, p.Snapshot) //nolint:wrapcheck // the plugin's own words
	case pluginproto.MethodSnapshotDelete:
		return nil, can.DeleteSnapshot(ctx, m, p.Snapshot) //nolint:wrapcheck // the plugin's own words
	}
	return nil, fmt.Errorf("the plugin does not know the call %q", method)
}

// providerMachine is a ProviderMachine answered by vgo.
type providerMachine struct {
	*machine // Output and Name
	wire     pluginproto.ProviderMachine
	settings Values
}

var _ ProviderMachine = (*providerMachine)(nil)

func (s *server) providerMachine(ctx context.Context, m pluginproto.ProviderMachine) *providerMachine {
	settings := Values{}
	for k, v := range m.Settings {
		settings[k] = plain(v)
	}
	return &providerMachine{
		machine: s.machine(ctx, pluginproto.Machine{Handle: m.Handle, Name: m.Name}), wire: m, settings: settings,
	}
}

func (m *providerMachine) ID() string         { return m.wire.ID }
func (m *providerMachine) ProjectDir() string { return m.wire.ProjectDir }
func (m *providerMachine) DataDir() string    { return m.wire.DataDir }
func (m *providerMachine) Settings() Values   { return m.settings }

func (m *providerMachine) Box() *Box {
	if m.wire.Box == nil {
		return nil
	}
	b := Box(*m.wire.Box)
	return &b
}

func (m *providerMachine) Ports() []ForwardedPort {
	var out []ForwardedPort
	for _, p := range m.wire.Ports {
		out = append(out, ForwardedPort(p))
	}
	return out
}

func (m *providerMachine) Created(ctx context.Context, id string) error {
	if id == "" {
		return errors.New("the ID of the machine is empty")
	}
	// Also when the call was cancelled: the machine may be there already.
	return m.s.peer.Call(context.WithoutCancel(ctx), pluginproto.MethodCreated, //nolint:wrapcheck // vgo says what failed
		pluginproto.CreatedParams{Handle: m.wire.Handle, ID: id}, nil)
}

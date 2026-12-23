// Package external is the provider whose machines the program of a plugin makes
// and runs. The plugin answers a few questions about one machine; what every
// provider of vgo has around that, from the box to the provisioners, is here.
//
// A plugin runs with the rights of the user. It is started when something about
// a machine of its provider is asked, and what it does or fails to do must not
// leave a machine that vgo does not know about.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package external

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/pluginstore"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

const (
	// privateKeyFile holds the key of a machine in its data directory.
	privateKeyFile = "private_key"
	// createFile is written before a machine is made, which makes the data
	// directory that the plugin is told of.
	createFile = "action_create"
)

// Plugin is a running plugin as its provider. pluginhost.Provider is one.
type Plugin interface {
	sdk.Provider
	sdk.Suspender
	sdk.Snapshotter
	sdk.PortForwarder
	// Done is closed when the plugin is gone.
	Done() <-chan struct{}
}

// Options is what the providers need. Everything but Progress and Log is
// required.
type Options struct {
	Platform platform.Platform
	Home     *state.Home
	Boxes    *box.Store
	// Progress shows the steps of "up". Nil shows nothing.
	Progress ui.Progress
	// Start runs the plugin that has the provider. stop ends it.
	Start func(ctx context.Context, kind string, log func(string)) (p Plugin, stop func() error, err error)
	// Log receives what a plugin prints. Nil discards it.
	Log func(line string)
	// Connect, DetectGuest, SecureAccess and InsecureKeys are the SSH side of
	// vgo.
	Connect      func(m core.MachineContext, info func(context.Context) (*core.SSHInfo, error)) (core.Communicator, error)
	DetectGuest  func(ctx context.Context, c core.Communicator, configured string) (core.Guest, error)
	SecureAccess func(ctx context.Context, m core.MachineContext, c core.Communicator, g core.Guest) error
	InsecureKeys func() ([]string, error)
	// Folders and Provisioning carry out the synced folders and provisioners.
	Folders      core.Folders
	Provisioning core.Provisioning

	// Replaced by tests.
	poll time.Duration // between two questions about a machine
	ask  time.Duration // how long a question may take
	work time.Duration // how long work may take without a word from the plugin
	tidy time.Duration // how long the clean-up after a failed "up" may take
}

// Providers are the providers of the installed plugins. Close them.
type Providers struct {
	Options

	mu   sync.Mutex
	open map[*link]struct{}
}

// New returns the providers. It starts no plugin.
func New(o Options) *Providers {
	if o.Progress == nil {
		o.Progress = ui.Discard
	}
	if o.Log == nil {
		o.Log = func(string) {}
	}
	if o.poll == 0 {
		o.poll = time.Second
	}
	if o.ask == 0 {
		o.ask = time.Minute
	}
	if o.work == 0 {
		o.work = 30 * time.Minute
	}
	if o.tidy == 0 {
		o.tidy = 5 * time.Minute
	}
	return &Providers{Options: o, open: map[*link]struct{}{}}
}

// backend is what the machines of one provider share.
type backend struct {
	*Providers
	kind pluginstore.InstalledProvider

	mu sync.Mutex
	// spare is the plugin that said the provider is usable. The first machine
	// goes on with it.
	spare *link
}

// Descriptor describes one provider from the record of its plugin, which is not
// started.
func (ps *Providers) Descriptor(kind pluginstore.InstalledProvider) core.ProviderDescriptor {
	b := &backend{Providers: ps, kind: kind}
	return core.ProviderDescriptor{
		Name:        kind.Type,
		BoxOptional: len(kind.BoxFormats) == 0,
		BoxFormats:  kind.BoxFormats,
		// Only a project, or the user, can choose a plugin.
		Defaultable: false,
		Costly:      true,
		Usable:      b.usable,
		New: func(m core.MachineContext) (core.Provider, error) {
			if ps.Start == nil || ps.Folders == nil || ps.Provisioning == nil || ps.Connect == nil {
				return nil, errors.New("external: the providers were made without all of their options")
			}
			return b.provider(m), nil
		},
	}
}

// provider backs one machine. It has a plugin process of its own, so that one
// that breaks takes no other machine with it.
type provider struct {
	*backend
	m core.MachineContext

	linkMu sync.Mutex
	link   *link
}

// provider returns the provider of a machine with the interfaces that the plugin
// can answer for.
func (b *backend) provider(m core.MachineContext) core.Provider {
	p := &provider{backend: b, m: m}
	switch {
	case b.kind.Snapshots && b.kind.Ports:
		return struct {
			*provider
			snapshotter
			portLister
		}{p, snapshotter{p}, portLister{p}}
	case b.kind.Snapshots:
		return struct {
			*provider
			snapshotter
		}{p, snapshotter{p}}
	case b.kind.Ports:
		return struct {
			*provider
			portLister
		}{p, portLister{p}}
	}
	return p
}

var (
	_ core.Provider     = (*provider)(nil)
	_ core.ScriptRunner = (*provider)(nil)
	_ core.Snapshotter  = snapshotter{}
	_ core.PortLister   = portLister{}
)

// Action returns the chain of the named action.
func (p *provider) Action(name action.Name) (action.Chain, bool) {
	switch name {
	case "up":
		return p.upChain(), true
	case "halt":
		return p.haltChain(), true
	case "destroy":
		return p.destroyChain(), true
	case "provision":
		return p.provisionChain(), true
	case "reload":
		return p.reloadChain(), true
	case "suspend":
		return p.suspendChain(), p.kind.Suspend
	case "resume":
		return p.resumeChain(), p.kind.Suspend
	case "snapshot_save":
		return p.snapshotSaveChain(), p.kind.Snapshots
	case "snapshot_restore":
		return p.snapshotRestoreChain(), p.kind.Snapshots
	case "snapshot_delete":
		return p.snapshotDeleteChain(), p.kind.Snapshots
	}
	return nil, false
}

// MachineIDChanged does nothing: every call to the plugin names the ID.
func (p *provider) MachineIDChanged() {}

// state asks the plugin about the machine. One without an ID was not created.
func (p *provider) state(ctx context.Context) (sdk.MachineState, error) {
	if p.m.ID() == "" {
		return sdk.NotCreated, nil
	}
	var got sdk.MachineState
	err := p.call(ctx, question, "say what the machine is doing", nil, func(ctx context.Context, x Plugin, m *machine) (err error) {
		got, err = x.State(ctx, m)
		return err
	})
	if err != nil {
		return "", err
	}
	switch got {
	case sdk.NotCreated, sdk.Stopped, sdk.Running:
		return got, nil
	case sdk.Suspended:
		if p.kind.Suspend {
			return got, nil
		}
	}
	return "", p.badAnswer(fmt.Sprintf("the state %q", string(got)))
}

var stateText = map[sdk.MachineState]string{
	sdk.NotCreated: "The environment has not yet been created. Run `vgo up` to\n" +
		"create the environment.",
	sdk.Running:   "The machine is running. To stop it, you can run `vgo halt`.",
	sdk.Stopped:   "The machine is stopped. To start it again, run `vgo up`.",
	sdk.Suspended: "The machine is suspended. To resume it, run `vgo resume` or `vgo up`.",
}

// State asks the plugin what the machine is doing.
func (p *provider) State(ctx context.Context) (core.State, error) {
	got, err := p.state(ctx)
	if err != nil {
		return core.State{}, err
	}
	return core.State{
		ID: core.StateID(got), Short: strings.ReplaceAll(string(got), "_", " "), Long: stateText[got],
	}, nil
}

// SSHInfo returns how to reach the machine, or nil while that is not known. What
// the configuration says wins over the plugin, as in Vagrant.
func (p *provider) SSHInfo(ctx context.Context) (*core.SSHInfo, error) {
	st, err := p.state(ctx)
	if err != nil || st != sdk.Running {
		return nil, err
	}
	var got *sdk.SSHInfo
	err = p.call(ctx, question, "say how to reach the machine", nil, func(ctx context.Context, x Plugin, m *machine) (err error) {
		got, err = x.SSHInfo(ctx, m)
		return err
	})
	if err != nil || got == nil {
		return nil, err
	}
	switch {
	case got.Host == "" || strings.HasPrefix(got.Host, "-") || strings.ContainsFunc(got.Host, notInHost):
		return nil, p.badAnswer(fmt.Sprintf("the SSH host %q", got.Host))
	case got.Port < 0 || got.Port > 65535:
		return nil, p.badAnswer(fmt.Sprintf("the SSH port %d", got.Port))
	case strings.HasPrefix(got.Username, "-") || strings.ContainsFunc(got.Username, notInHost):
		return nil, p.badAnswer(fmt.Sprintf("the SSH user %q", got.Username))
	}
	for _, path := range got.PrivateKeyPaths {
		if !filepath.IsAbs(path) {
			return nil, p.badAnswer(fmt.Sprintf("the key path %q, which is not absolute", path))
		}
	}
	cfg := p.m.Config().SSH
	out := &core.SSHInfo{Host: cfg.Host.Or(got.Host), Port: cfg.Port.Or(got.Port), Username: got.Username}
	if out.Port == 0 {
		out.Port = 22
	}
	if name := cfg.Username.Or(""); name != "" {
		out.Username = name
	}
	if out.Username == "" {
		out.Username = cfg.Default.Username.V
	}
	if out.PrivateKeyPaths, err = p.keys(got.PrivateKeyPaths); err != nil {
		return nil, err
	}
	return out, nil
}

// notInHost finds what no host name, address or user name holds.
func notInHost(r rune) bool { return r <= ' ' || r == 0x7f }

// keys returns the private keys to log in with: the configured ones, else the
// key vgo gave the machine, else those of the plugin, else the insecure ones.
func (p *provider) keys(given []string) ([]string, error) {
	if paths := p.m.Config().SSH.PrivateKeyPath.V; len(paths) > 0 {
		out := make([]string, len(paths))
		for i, path := range paths {
			var err error
			if out[i], err = p.expand(path); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	own := filepath.Join(p.m.Data().Dir(), privateKeyFile)
	switch _, err := os.Stat(own); {
	case err == nil:
		return []string{own}, nil
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("look for the key of the machine: %w", err)
	}
	if len(given) > 0 {
		return given, nil
	}
	keys, err := p.InsecureKeys()
	if err != nil {
		return nil, fmt.Errorf("prepare the insecure key: %w", err)
	}
	return keys, nil
}

// expand resolves a configured path as Ruby's expand_path does from the project
// directory.
func (p *provider) expand(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := p.Platform.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find the home directory: %w", err)
		}
		return filepath.Join(home, strings.TrimPrefix(path, "~")), nil
	}
	if filepath.IsAbs(path) {
		return path, nil
	}
	return filepath.Join(p.m.ProjectDir(), path), nil
}

// RunScript runs a script in the running machine, for the run_remote of a
// trigger.
func (p *provider) RunScript(ctx context.Context, script *config.Provisioner) error {
	access := core.ScriptAccess{
		Connect: p.Connect, SSHInfo: p.SSHInfo, DetectGuest: p.DetectGuest, Provisioning: p.Provisioning,
	}
	return access.Run(ctx, p.m, script) //nolint:wrapcheck // says what failed
}

// portLister is the core.PortLister of a plugin that forwards ports.
type portLister struct{ p *provider }

// ForwardedPorts asks the plugin which ports the machine forwards.
func (l portLister) ForwardedPorts(ctx context.Context) ([]core.ForwardedPort, error) {
	if l.p.m.ID() == "" {
		return nil, nil
	}
	var got []sdk.ForwardedPort
	err := l.p.call(ctx, question, "list its forwarded ports", nil, func(ctx context.Context, x Plugin, m *machine) (err error) {
		got, err = x.ForwardedPorts(ctx, m)
		return err
	})
	if err != nil {
		return nil, err
	}
	var out []core.ForwardedPort
	for _, port := range got {
		out = append(out, core.ForwardedPort{Guest: port.Guest, Host: port.Host})
	}
	return out, nil
}

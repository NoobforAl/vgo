package pluginstore

import (
	"context"
	"fmt"
	"slices"

	"github.com/NoobforAl/vgo/internal/pluginhost"
	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

var (
	_ pluginhost.Provisioners = (*Store)(nil)
	_ pluginhost.Folders      = (*Store)(nil)
)

// named adds the name of the plugin to an error.
func named(name string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("plugin %q: %w", name, err)
}

// Start runs an installed plugin. log receives what it prints. Close it.
func (s *Store) Start(ctx context.Context, p Plugin, log func(string)) (*pluginhost.Client, error) {
	client, err := pluginhost.Start(ctx, pluginhost.Options{Path: p.Path(), Log: log})
	if err != nil {
		return nil, named(p.Name, err)
	}
	return client, nil
}

// types lists what the installed plugins provide of one kind, without the names
// of vgo itself, which always come first. A home that cannot be read has none;
// starting one says why.
func (s *Store) types(kind Kind) []string {
	plugins, _, err := s.List()
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range plugins {
		for _, t := range provided(p.Description) {
			if t.kind == kind && !Builtin(kind, t.name) {
				out = append(out, t.name)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// startType runs the plugin that has the type.
func (s *Store) startType(ctx context.Context, kind Kind, name string,
	log func(string),
) (*pluginhost.Client, string, func() error, error) {
	plugins, _, err := s.List()
	if err != nil {
		return nil, "", nil, err
	}
	for _, p := range plugins {
		if Builtin(kind, name) || !slices.Contains(provided(p.Description), thing{kind, name}) {
			continue
		}
		client, err := s.Start(ctx, p, log)
		if err != nil {
			return nil, "", nil, err
		}
		return client, p.Name, func() error { return named(p.Name, client.Close()) }, nil
	}
	return nil, "", nil, ErrNoType.With("kind", kind).With("type", name)
}

// ProvisionerTypes lists the provisioner types of the installed plugins.
func (s *Store) ProvisionerTypes() []string { return s.types(Provisioner) }

// Provisioner starts the plugin that has the provisioner type. The caller calls
// stop when it is done.
func (s *Store) Provisioner(ctx context.Context, kind string, log func(string)) (sdk.Provisioner, func() error, error) {
	client, name, stop, err := s.startType(ctx, Provisioner, kind, log)
	if err != nil {
		return nil, nil, err
	}
	return provisioner{name, client.Provisioner(kind)}, stop, nil
}

// FolderTypes lists the synced folder types of the installed plugins.
func (s *Store) FolderTypes() []string { return s.types(SyncedFolder) }

// SyncedFolder starts the plugin that has the synced folder type, as
// Provisioner does.
func (s *Store) SyncedFolder(ctx context.Context, kind string, log func(string)) (sdk.SyncedFolder, func() error, error) {
	client, name, stop, err := s.startType(ctx, SyncedFolder, kind, log)
	if err != nil {
		return nil, nil, err
	}
	return syncedFolder{name, client.SyncedFolder(kind)}, stop, nil
}

// InstalledProvider is a provider that an installed plugin has.
type InstalledProvider struct {
	pluginproto.Provider
	Plugin string // the name of the plugin
}

// Providers lists the providers of the installed plugins as their records
// describe them. It starts no plugin.
func (s *Store) Providers() []InstalledProvider {
	plugins, _, err := s.List()
	if err != nil {
		return nil
	}
	var out []InstalledProvider
	for _, p := range plugins {
		for _, d := range p.Providers {
			taken := slices.ContainsFunc(out, func(o InstalledProvider) bool { return o.Type == d.Type })
			if !taken && !Builtin(Provider, d.Type) {
				out = append(out, InstalledProvider{Provider: d, Plugin: p.Name})
			}
		}
	}
	return out
}

// StartProvider starts the plugin that has the provider. The caller calls stop
// when it is done. Unlike those of the other kinds, the errors of the provider
// do not name the plugin.
func (s *Store) StartProvider(ctx context.Context, kind string, log func(string)) (*pluginhost.Provider, func() error, error) {
	client, _, stop, err := s.startType(ctx, Provider, kind, log)
	if err != nil {
		return nil, nil, err
	}
	return client.Provider(kind), stop, nil
}

// provisioner names the plugin in the errors of its provisioner.
type provisioner struct {
	name string
	p    sdk.Provisioner
}

func (p provisioner) Configure(ctx context.Context, settings sdk.Values) error {
	return named(p.name, p.p.Configure(ctx, settings))
}

func (p provisioner) Provision(ctx context.Context, m sdk.Machine) error {
	return named(p.name, p.p.Provision(ctx, m))
}

// syncedFolder names the plugin in the errors of its synced folders.
type syncedFolder struct {
	name string
	f    sdk.SyncedFolder
}

func (f syncedFolder) Usable(ctx context.Context, m sdk.Machine) error {
	return named(f.name, f.f.Usable(ctx, m))
}

func (f syncedFolder) Enable(ctx context.Context, m sdk.Machine, folders []sdk.Folder) error {
	return named(f.name, f.f.Enable(ctx, m, folders))
}

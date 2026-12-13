package pluginhost

import (
	"context"
	"errors"

	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// Provisioner returns a provisioner of the type that the plugin carries out.
// Configure it first. The errors are the plugin's own words.
func (c *Client) Provisioner(kind string) sdk.Provisioner {
	return &provisioner{c: c, kind: kind}
}

type provisioner struct {
	c        *Client
	kind     string
	instance uint64
}

func (p *provisioner) Configure(ctx context.Context, settings sdk.Values) error {
	var result pluginproto.InstanceResult
	err := p.c.peer.Call(ctx, pluginproto.MethodConfigure,
		pluginproto.ConfigureParams{Type: p.kind, Settings: pluginproto.Settings(settings)}, &result)
	if err != nil {
		return err //nolint:wrapcheck // the caller names the provisioner
	}
	p.instance = result.Instance
	return nil
}

func (p *provisioner) Provision(ctx context.Context, m sdk.Machine) error {
	if p.instance == 0 {
		return errors.New("the provisioner was not configured")
	}
	return p.c.peer.Call(ctx, pluginproto.MethodProvision, //nolint:wrapcheck // the caller names the provisioner
		pluginproto.ProvisionParams{Instance: p.instance, Machine: p.c.register(m)}, nil)
}

// SyncedFolder returns the synced folders of the type that the plugin carries
// out. The errors are the plugin's own words.
func (c *Client) SyncedFolder(kind string) sdk.SyncedFolder {
	return &syncedFolder{c: c, kind: kind}
}

type syncedFolder struct {
	c    *Client
	kind string
}

func (s *syncedFolder) Usable(ctx context.Context, m sdk.Machine) error {
	return s.c.peer.Call(ctx, pluginproto.MethodUsable, //nolint:wrapcheck // the caller names the type
		pluginproto.FolderParams{Type: s.kind, Machine: s.c.register(m)}, nil)
}

func (s *syncedFolder) Enable(ctx context.Context, m sdk.Machine, folders []sdk.Folder) error {
	wire := make([]pluginproto.Folder, 0, len(folders))
	for _, f := range folders {
		wire = append(wire, pluginproto.Folder{ID: f.ID, HostPath: f.HostPath, GuestPath: f.GuestPath, Options: pluginproto.Settings(f.Options)})
	}
	return s.c.peer.Call(ctx, pluginproto.MethodEnable, //nolint:wrapcheck // the caller names the type
		pluginproto.FolderParams{Type: s.kind, Machine: s.c.register(m), Folders: wire}, nil)
}

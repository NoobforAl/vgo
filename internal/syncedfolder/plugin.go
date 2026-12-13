package syncedfolder

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/pluginhost"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// pluginTypes are the types the installed plugins provide.
func (o Options) pluginTypes() []string {
	if o.Plugins == nil {
		return nil
	}
	return o.Plugins.FolderTypes()
}

// checkPlugin refuses the settings of a folder that only a built-in type acts
// on: a plugin is not given them, so they would be lost.
func checkPlugin(f folder) error {
	s := &f.set
	written := []struct {
		option string
		is     bool
	}{
		{"owner", s.Owner.State == config.Set},
		{"group", s.Group.State == config.Set},
		{"mount_options", len(s.MountOptions.V) > 0},
		{"automount", s.Automount.V},
		{"SharedFoldersEnableSymlinksCreate", s.SymlinksCreate.State == config.Set},
		{"nfs_version", s.NFSVersion.State == config.Set},
		{"nfs_udp", s.NFSUDP.State == config.Set},
		{"nfs_export", s.NFSExport.State == config.Set},
		{"map_uid", s.MapUID.State == config.Set},
		{"map_gid", s.MapGID.State == config.Set},
		{"smb_username", s.SMBUsername.State == config.Set},
		{"smb_password", s.SMBPassword.State == config.Set},
		{"smb_host", s.SMBHost.State == config.Set},
		{"smb_id", s.SMBID.State == config.Set},
		{"docker_consistency", s.DockerConsistency.State == config.Set},
		{"ignore", s.Ignore.V},
	}
	for _, w := range written {
		if w.is {
			return ErrUnsupported.With("folder", label(s)).
				With("what", fmt.Sprintf("%s with the type %q", w.option, f.kind)).
				With("reason", fmt.Sprintf("The plugin is not given it. An option for the plugin is written %s__<name>.", f.kind))
		}
	}
	// The guest may be any system, so the form of the path is the plugin's to judge.
	if strings.TrimSpace(f.guest()) == "" {
		return ErrInvalid.With("folder", label(s)).
			With("reason", fmt.Sprintf("the type %q needs a guest path", f.kind))
	}
	return nil
}

func pluginError(kind, what string, err error) error {
	return ErrPlugin.With("type", kind).With("what", what).With("reason", err.Error()).Wrap(err)
}

// enablePlugins hands the folders of each plugin type to its plugin.
func (s *manager) enablePlugins(ctx context.Context, t core.FolderTarget, folders []folder) error {
	var kinds []string
	byKind := map[string][]sdk.Folder{}
	for _, f := range folders {
		if !f.set.Plugin {
			continue
		}
		if !slices.Contains(kinds, f.kind) {
			kinds = append(kinds, f.kind)
		}
		byKind[f.kind] = append(byKind[f.kind], sdk.Folder{
			ID: f.id(), HostPath: f.host, GuestPath: f.guest(), Options: f.set.PluginSettings(f.kind),
		})
	}
	for _, kind := range kinds {
		if err := s.enablePlugin(ctx, t, kind, byKind[kind]); err != nil {
			return err
		}
	}
	return nil
}

func (s *manager) enablePlugin(ctx context.Context, t core.FolderTarget, kind string, folders []sdk.Folder) error {
	ui := t.Machine.UI()
	said := func(line string) { ui.Detail(line) }
	plugin, stop, err := s.Plugins.SyncedFolder(ctx, kind, said)
	if err != nil {
		return pluginError(kind, "could not be started", err)
	}
	defer func() {
		// What the plugin did stands; how it left is only worth a warning.
		if err := stop(); err != nil {
			ui.Warn(fmt.Sprintf("The plugin of the synced folder type %q did not end cleanly: %s", kind, err))
		}
	}()
	machine := &pluginhost.Machine{
		MachineName:  t.Machine.Name(),
		ProviderName: t.Machine.ProviderName(),
		Say:          said,
		Connect: func(context.Context) (core.Communicator, error) {
			if t.Communicator == nil {
				return nil, errors.New("there is no connection to the machine")
			}
			return t.Communicator, nil
		},
		Borrowed: true,
	}
	if err := plugin.Usable(ctx, machine); err != nil {
		return pluginError(kind, "cannot be used with this machine", err)
	}
	ui.Output(fmt.Sprintf("Setting up %q synced folders...", kind))
	for _, f := range folders {
		ui.Detail(f.HostPath + " => " + f.GuestPath)
	}
	if err := plugin.Enable(ctx, machine, folders); err != nil {
		return pluginError(kind, "could not set up the folders", err)
	}
	return nil
}

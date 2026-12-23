// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package libvirt

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/syncedfolder"
)

// communicatorSSH is the only way vgo reaches a libvirt machine.
const communicatorSSH = "ssh"

// place says where a setting was written, if it was written.
func place(pos source.Pos) string {
	if pos.File == "" {
		return ""
	}
	return fmt.Sprintf(" (%s:%d)", pos.File, pos.Line)
}

// checkSupported refuses a configuration "up" cannot carry out.
func checkSupported(cfg *config.Config) error {
	var out []string
	add := func(pos source.Pos, format string, args ...any) {
		out = append(out, "- "+fmt.Sprintf(format, args...)+place(pos))
	}
	vm := &cfg.VM
	if _, ok := vm.BaseAddress.Get(); ok {
		add(vm.BaseAddress.Pos, "config.vm.base_address")
	}
	if mac, ok := vm.BaseMAC.Get(); ok && mac != "" {
		add(vm.BaseMAC.Pos, "config.vm.base_mac")
	}
	if c, ok := vm.Communicator.Get(); ok && c != communicatorSSH {
		add(vm.Communicator.Pos, "config.vm.communicator %q: only \"ssh\" works", c)
	}
	if len(vm.BoxDownloadOptions.V) > 0 {
		add(vm.BoxDownloadOptions.Pos, "config.vm.box_download_options")
	}
	for _, d := range vm.Disks {
		add(d.Pos, "config.vm.disk")
	}
	for _, c := range vm.CloudInits {
		add(c.Pos, "config.vm.cloud_init")
	}
	for _, n := range vm.Networks {
		switch n.Type {
		case config.ForwardedPort:
			// The one vgo adds by itself has no place in a file.
			if !n.Disabled.V && n.Pos.File != "" {
				add(n.Pos, "a forwarded port (guest %d): reach the machine by its own address, which \"vgo ssh-config\" shows", n.Guest.V)
			}
		case config.PublicNetwork:
			add(n.Pos, "config.vm.network \"public_network\"")
		case config.PrivateNetwork:
			for _, option := range networkOptions(n) {
				add(n.Pos, "config.vm.network \"private_network\" with %s", option)
			}
		}
	}
	if len(out) > 0 {
		return ErrUnsupported.With("settings", strings.Join(out, "\n"))
	}
	return nil
}

// networkOptions returns the options of a private network that were written and
// that vgo does not carry out with libvirt.
func networkOptions(n *config.Network) []string {
	var out []string
	for _, o := range []struct {
		name string
		used bool
	}{
		{"adapter", n.Adapter.State == config.Set}, {"adapter_ip", n.AdapterIP.V != ""},
		{"dhcp_ip", n.DHCPIP.V != ""}, {"dhcp_lower", n.DHCPLower.V != ""}, {"dhcp_upper", n.DHCPUpper.V != ""},
		{"name", n.Name.V != ""}, {"nic_type (libvirt.nic_model_type works)", n.NICType.V != ""},
		{"intnet", n.IntNet.V != ""}, {"hostname (config.vm.hostname works)", n.Hostname.V},
		{"ip6 (an IPv6 address goes in ip)", n.IP6.V != ""}, {"alias", len(n.Alias.V) > 0},
		{"subnet", n.Subnet.V != ""},
	} {
		if o.used {
			out = append(out, o.name)
		}
	}
	for _, e := range n.ProviderOptions {
		if strings.HasPrefix(e.Key, Name+"__") {
			out = append(out, e.Key)
		}
	}
	return out
}

const folderHint = "libvirt has no shared folders that vgo sets up. Use type: \"rsync\" (rsync must\n" +
	"be installed on this computer), or turn the folder off, for the one of the\n" +
	"project with:\n\n" +
	"  config.vm.synced_folder \".\", \"/vagrant\", disabled: true"

// view is a machine with another configuration.
type view struct {
	core.MachineContext
	cfg *config.Config
}

// Config implements core.MachineContext.
func (v view) Config() *config.Config { return v.cfg }

// isDefaultFolder reports the /vagrant folder that vgo adds by itself, which no
// file declares.
func isDefaultFolder(f *config.SyncedFolder) bool { return f.Pos.File == "" && f.Name == "/vagrant" }

// folderView is the machine as the synced folders are to see it: without the
// default folder when nothing can set that one up, which is no error (ADR-032).
func (p *provider) folderView(m core.MachineContext) core.MachineContext {
	cfg := m.Config()
	i := slices.IndexFunc(cfg.VM.SyncedFolders, isDefaultFolder)
	if i < 0 || cfg.VM.SyncedFolders[i].Disabled.V {
		return m
	}
	only := *cfg
	only.VM.SyncedFolders = cfg.VM.SyncedFolders[i : i+1]
	if !errors.Is(p.Folders.Check(view{m, &only}), syncedfolder.ErrNoDefaultType) {
		return m
	}
	without := *cfg
	without.VM.SyncedFolders = slices.Delete(slices.Clone(cfg.VM.SyncedFolders), i, i+1)
	return view{m, &without}
}

// checkFolders refuses the synced folders that cannot be set up.
func (p *provider) checkFolders(m core.MachineContext) error {
	err := p.Folders.Check(p.folderView(m))
	if errors.Is(err, syncedfolder.ErrNoDefaultType) || errors.Is(err, syncedfolder.ErrUnusable) ||
		errors.Is(err, syncedfolder.ErrUnsupported) || errors.Is(err, syncedfolder.ErrRsyncNotFound) {
		return fmt.Errorf("%w\n\n%s", err, folderHint)
	}
	return err
}

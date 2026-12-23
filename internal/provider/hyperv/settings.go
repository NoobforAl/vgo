// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package hyperv

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/syncedfolder"
)

// communicatorSSH is the only way vgo reaches a Hyper-V machine.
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
	if len(out) > 0 {
		return ErrUnsupported.With("settings", strings.Join(out, "\n"))
	}
	return nil
}

// networkOptions returns the options of a network that were written and that
// nothing acts on with Hyper-V.
func networkOptions(n *config.Network) []string {
	var out []string
	for _, o := range []struct {
		name string
		pos  source.Pos
	}{
		{"type", n.AddressType.Pos}, {"ip", n.IP.Pos}, {"netmask", n.Netmask.Pos}, {"ip6", n.IP6.Pos},
		{"adapter", n.Adapter.Pos}, {"adapter_ip", n.AdapterIP.Pos}, {"dhcp_ip", n.DHCPIP.Pos},
		{"dhcp_lower", n.DHCPLower.Pos}, {"dhcp_upper", n.DHCPUpper.Pos}, {"name", n.Name.Pos},
		{"mac", n.MAC.Pos}, {"nic_type", n.NICType.Pos}, {"auto_config", n.AutoConfig.Pos},
		{"intnet", n.IntNet.Pos}, {"hostname", n.Hostname.Pos}, {"alias", n.Alias.Pos},
		{"subnet", n.Subnet.Pos}, {"use_dhcp_assigned_default_route", n.DefaultRoute.Pos},
	} {
		if o.pos.File != "" {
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

// warnIgnored says which settings of the networks Hyper-V does nothing with.
// Vagrant ignores them without a word.
func warnIgnored(m core.MachineContext) {
	vm := &m.Config().VM
	u := m.UI()
	var forwards []string
	public := 0
	for _, n := range vm.Networks {
		if n.Type == config.ForwardedPort {
			// The forwarded port vgo adds by itself has no place in a file.
			if !n.Disabled.V && n.Pos.File != "" {
				forwards = append(forwards, fmt.Sprintf("  guest %d to host %d%s", n.Guest.V, n.Host.V, place(n.Pos)))
			}
			continue
		}
		options := networkOptions(n)
		if n.Type == config.PublicNetwork {
			if public++; public == 2 {
				u.Warn("vgo connects a Hyper-V machine to one virtual switch and adds no adapters, so\n" +
					"further public networks have no effect" + place(n.Pos) + ".")
			}
			if len(n.Bridge.V) == 0 && len(options) == 0 {
				u.Warn("Hyper-V adds no adapter for a \"public_network\" that names no switch with\n" +
					"\"bridge\"" + place(n.Pos) + ".")
			}
		}
		switch {
		case n.Type == config.PrivateNetwork:
			u.Warn(fmt.Sprintf("Hyper-V sets up no private network: %q%s has no effect. vgo creates no\n"+
				"switch, adapter or address.", n.Type, place(n.Pos)))
		case len(options) > 0:
			u.Warn(fmt.Sprintf("With Hyper-V, a %q%s only chooses a switch with \"bridge\". These\n"+
				"options are not applied: %s. Set the address up inside the machine.",
				n.Type, place(n.Pos), strings.Join(options, ", ")))
		}
	}
	if len(forwards) > 0 {
		u.Warn("Hyper-V has no forwarded ports, so these are not set up. Reach the machine\n" +
			"by its own address, which \"vgo ssh-config\" shows:\n" + strings.Join(forwards, "\n"))
	}
	if mac, ok := vm.BaseMAC.Get(); ok && mac != "" {
		u.Warn("config.vm.base_mac" + place(vm.BaseMAC.Pos) + " is not used by Hyper-V; hyperv.mac sets the address.")
	}
}

const folderHint = "Hyper-V has no shared folders of its own. Use type: \"rsync\"\n" +
	"(rsync must be installed on this computer) or type: \"smb\" (vgo must run as an\n" +
	"administrator, and the machine logs in to this computer), or turn the folder off,\n" +
	"for the one of the project with:\n\n" +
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

// vmSwitch is a virtual switch of the computer.
type vmSwitch struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

// defaultSwitchID is the ID Windows gives its "Default Switch" everywhere.
const defaultSwitchID = "c08cb7b8-9b3c-408e-8e30-5e16a3aeb444"

// bridges returns what the public networks ask to be bridged to, in order.
func bridges(cfg *config.Config) []string {
	var out []string
	for _, n := range cfg.VM.Networks {
		if n.Type == config.PublicNetwork {
			out = append(out, n.Bridge.V...)
		}
	}
	return out
}

// selectSwitch picks the switch a machine is connected to: the first one a
// bridge names, else the only one, else the Default Switch.
func selectSwitch(all []vmSwitch, wanted []string) (vmSwitch, error) {
	if len(all) == 0 {
		return vmSwitch{}, ErrNoSwitches
	}
	lines := make([]string, len(all))
	for i, s := range all {
		lines[i] = fmt.Sprintf("  %s (%s, ID %s)", s.Name, s.Type, s.ID)
	}
	fail := func(format string, args ...any) (vmSwitch, error) {
		return vmSwitch{}, ErrSwitch.With("reason", fmt.Sprintf(format, args...)).With("switches", strings.Join(lines, "\n"))
	}
	for _, name := range wanted {
		found := slices.DeleteFunc(slices.Clone(all), func(s vmSwitch) bool {
			return !strings.EqualFold(s.Name, name) && !strings.EqualFold(s.ID, name)
		})
		switch {
		case len(found) == 1:
			return found[0], nil
		case len(found) > 1:
			return fail("several switches have the name %q; give the ID", name)
		}
	}
	if len(wanted) > 0 {
		return fail("none is named %q", strings.Join(wanted, "\" or \""))
	}
	if len(all) == 1 {
		return all[0], nil
	}
	if i := slices.IndexFunc(all, func(s vmSwitch) bool { return strings.EqualFold(s.ID, defaultSwitchID) }); i >= 0 {
		return all[i], nil
	}
	return fail("there are several and none is the Default Switch")
}

// chooseSwitch decides, before anything is changed, which switch the machine
// gets. One that was set up before keeps its own unless a bridge names another.
func (p *provider) chooseSwitch(ctx context.Context, s *session, create bool) error {
	s.toSwitch = vmSwitch{}
	wanted := bridges(s.m.Config())
	if !create && len(wanted) == 0 {
		_, err := s.m.Data().ReadFile(configuredFile)
		switch {
		case err == nil:
			return nil
		case !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("read whether the machine was set up: %w", err)
		}
	}
	var got struct {
		Switches []vmSwitch `json:"switches"`
	}
	if err := p.call(ctx, scriptSwitches, nil, &got); err != nil {
		return fmt.Errorf("list the virtual switches: %w", err)
	}
	chosen, err := selectSwitch(got.Switches, wanted)
	if err != nil {
		return err
	}
	s.toSwitch = chosen
	return nil
}

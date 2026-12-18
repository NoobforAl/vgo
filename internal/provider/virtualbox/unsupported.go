// SPDX-License-Identifier: MIT

package virtualbox

import (
	"fmt"
	"strings"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/source"
)

// unsupported lists the settings "up" would have to carry out and cannot yet.
// Synced folders and provisioners are checked by what carries them out. A value
// that cannot be used at all is the error.
func (p *provider) unsupported(cfg *config.Config, vbox string) ([]string, error) {
	var out []string
	add := func(pos source.Pos, format string, args ...any) {
		text := "- " + fmt.Sprintf(format, args...)
		if pos.File != "" {
			text += fmt.Sprintf(" (%s:%d)", pos.File, pos.Line)
		}
		out = append(out, text)
	}
	vm := &cfg.VM

	if _, ok := vm.BaseAddress.Get(); ok {
		add(vm.BaseAddress.Pos, "config.vm.base_address")
	}
	if c, ok := vm.Communicator.Get(); ok && c != "ssh" && c != communicatorNone && c != config.CommunicatorWinRM {
		add(vm.Communicator.Pos, "config.vm.communicator %q: only \"ssh\", \"winrm\" and \"none\" work", c)
	}
	if len(vm.BoxDownloadOptions.V) > 0 {
		add(vm.BoxDownloadOptions.Pos, "config.vm.box_download_options")
	}
	for _, n := range vm.Networks {
		if n.Type == config.ForwardedPort && !n.Disabled.V && n.Adapter.Or(1) != 1 {
			add(n.Pos, "a forwarded port on adapter %d: only adapter 1 (NAT) is set up", n.Adapter.V)
		}
	}
	nics, err := compileNetworks(cfg, add)
	if err != nil {
		return nil, err
	}
	// VirtualBox 7 on macOS has another kind of host-only network.
	if p.Platform.OS == "darwin" && !olderThan(vbox, "7.0") {
		for _, n := range nics {
			if n.kind == kindHostOnly {
				add(source.Pos{}, "a host-only network (adapter %d) with VirtualBox %s on macOS", n.slot, vbox)
			}
		}
	}
	p.unsupportedWindows(cfg, nics, add)
	unsupportedDisks(vm, add)
	unsupportedCloudInit(vm, add)
	if vb := vm.VirtualBox; vb != nil {
		if vb.LinkedClone.V {
			add(vb.LinkedClone.Pos, "virtualbox.linked_clone")
		}
		if _, ok := vb.LinkedCloneSnapshot.Get(); ok {
			add(vb.LinkedCloneSnapshot.Pos, "virtualbox.linked_clone_snapshot")
		}
		if vb.DestroyUnusedNetworks.V {
			add(vb.DestroyUnusedNetworks.Pos, "virtualbox.destroy_unused_network_interfaces")
		}
	}
	return out, nil
}

// checkSupported refuses a configuration "up" cannot carry out.
func (p *provider) checkSupported(cfg *config.Config, vbox string) error {
	list, err := p.unsupported(cfg, vbox)
	if err != nil {
		return err
	}
	if len(list) > 0 {
		return ErrUnsupported.With("settings", strings.Join(list, "\n"))
	}
	return nil
}

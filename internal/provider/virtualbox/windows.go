// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/core"
	guestos "github.com/NoobforAl/vgo/internal/guest"
)

var _ core.LoopbackForwarder = (*provider)(nil)

// connect returns the communicator of the machine, which does not connect yet.
func (p *provider) connect(m core.MachineContext) (core.Communicator, error) {
	if m.Config().UsesWinRM() {
		return p.ConnectWinRM(m, p)
	}
	return p.Connect(m, p.SSHInfo)
}

// LoopbackPort returns the port of 127.0.0.1 that the NAT adapter forwards to
// the guest port. A rule bound to another address of this computer does not
// count: what listens on 127.0.0.1 there is not the machine.
func (p *provider) LoopbackPort(ctx context.Context, guestPort int) (int, bool, error) {
	info, found, err := p.info(ctx)
	if err != nil || !found || vmState(info) != stateRunning {
		return 0, false, err
	}
	port, best := 0, -1
	for _, r := range info.Forwards {
		if r.GuestPort != guestPort || r.Protocol == "udp" {
			continue
		}
		score := 0
		switch r.HostIP {
		case "127.0.0.1":
			score = 1
		case "", "0.0.0.0":
		default:
			continue
		}
		if score >= best {
			port, best = r.HostPort, score
		}
	}
	return port, true, nil
}

// unsupportedWindows lists what "up" cannot carry out in a Windows machine, and
// refuses a Windows guest it has no way to reach.
func (p *provider) unsupportedWindows(cfg *config.Config, nics []nic, add func(source.Pos, string, ...any)) {
	vm := &cfg.VM
	if !cfg.UsesWinRM() {
		return
	}
	if p.ConnectWinRM == nil {
		add(vm.Communicator.Pos, "config.vm.communicator \"winrm\"")
		return
	}
	if g, ok := vm.Guest.Get(); ok && g != "" && g != guestos.Windows && g != ":"+guestos.Windows {
		add(vm.Guest.Pos, "config.vm.guest %q with the winrm communicator, which reaches Windows only", g)
	}
	for _, n := range nics {
		if n.configure && n.autoConfig {
			add(source.Pos{}, "the address of the network on adapter %d: vgo does not set up networks in\n"+
				"  Windows; with auto_config: false the adapter is attached and you set it up yourself", n.slot)
		}
	}
	if name, ok := vm.Hostname.Get(); ok && name != "" && vm.AllowHostsModification.V {
		if reason := guestos.ValidComputerName(name); reason != "" {
			add(vm.Hostname.Pos, "config.vm.hostname %q: %s", name, reason)
		}
	}
	if len(vm.CloudInits) > 0 {
		add(vm.CloudInits[0].Pos, "config.vm.cloud_init with the winrm communicator")
	}
}

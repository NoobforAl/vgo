// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package project

import (
	"context"
	"fmt"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/communicator/winrm"
	"github.com/NoobforAl/vgo/internal/core"
)

// RDP says how the remote desktop of a machine is reached. Port is 0 when the
// machine is on this computer and nothing forwards a port to it.
type RDP struct {
	Host               string
	Port               int
	Username, Password string
}

// RDPInfo is Vagrant's get_rdp_info, for "rdp" and "winrm-config". Unlike
// Vagrant, config.rdp.username is used when it is written.
func RDPInfo(ctx context.Context, inv *cli.Invocation, m *core.Machine) (RDP, error) {
	cfg := m.Config()
	var out RDP
	if cfg.UsesWinRM() {
		at, err := WinRMAddress(ctx, m)
		if err != nil {
			return out, err
		}
		out = RDP{Host: at.Host, Username: cfg.WinRM.Username.V, Password: cfg.WinRM.Password.V}
	} else {
		info, err := SSHInfo(ctx, inv.Platform, m)
		if err != nil {
			return out, err
		}
		out = RDP{Host: info.Host, Username: info.Username, Password: cfg.SSH.Password.V}
	}
	if v := cfg.RDP.Username.V; v != "" {
		out.Username = v
	}
	if !winrm.Local(out.Host) {
		out.Port = cfg.RDP.Port.V
		return out, nil
	}
	ports, ok := m.Provider().(core.LoopbackForwarder)
	if !ok {
		return out, nil
	}
	port, _, err := ports.LoopbackPort(ctx, cfg.RDP.SearchPort.V)
	if err != nil {
		return out, fmt.Errorf("find the RDP port of machine %q: %w", m.Name(), err)
	}
	out.Port = port
	return out, nil
}

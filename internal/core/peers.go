// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import "context"

// PeerSSH is how to reach one machine of a project over SSH. Info is nil when
// the machine does not run, and Err says why it could not be asked.
type PeerSSH struct {
	Name string
	Info *SSHInfo
	Err  error
}

// ProjectMachines returns the names of the machines of the project, this one
// included, in the order defined. The ansible provisioners name them all in
// their inventory.
func (m *Machine) ProjectMachines() []string { return m.env.MachineNames() }

// ProjectSSH says how to reach every machine of the project that exists, this
// one included, in the order defined. A machine that cannot be asked is
// returned with the reason, so that the others can still be used.
func (m *Machine) ProjectSSH(ctx context.Context) ([]PeerSSH, error) {
	var out []PeerSSH
	for _, name := range m.env.MachineNames() {
		if name == m.name {
			info, err := m.impl.SSHInfo(ctx)
			out = append(out, PeerSSH{Name: name, Info: info, Err: err})
			continue
		}
		active, err := m.env.activeProviders(name)
		if err != nil {
			return nil, err
		}
		if len(active) == 0 {
			continue
		}
		peer := PeerSSH{Name: name}
		other, err := m.env.Machine(ctx, name, active[0])
		if err == nil {
			peer.Info, err = other.impl.SSHInfo(ctx)
		}
		peer.Err = err
		out = append(out, peer)
	}
	return out, nil
}

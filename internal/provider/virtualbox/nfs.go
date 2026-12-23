// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/core"
)

// addressWait is how long vgo waits for VirtualBox to learn the address DHCP
// gave the machine.
const addressWait = 30 * time.Second

var _ core.NFSProvider = (*provider)(nil)

// hostOnlyNICs are the adapters NFS can use: the host has an address in their
// network. That is not so with NAT, a bridge or an internal network.
func (p *provider) hostOnlyNICs() ([]nic, error) {
	nics, err := compileNetworks(p.m.Config(), func(source.Pos, string, ...any) {})
	if err != nil {
		return nil, err
	}
	nics = slices.DeleteFunc(nics, func(n nic) bool { return n.kind != kindHostOnly })
	if len(nics) == 0 {
		return nil, ErrNFSNoHostOnly
	}
	return nics, nil
}

// CheckNFS implements core.NFSProvider.
func (p *provider) CheckNFS() error {
	_, err := p.hostOnlyNICs()
	return err
}

// NFSAddresses implements core.NFSProvider with the first host-only network.
func (p *provider) NFSAddresses(ctx context.Context) (core.NFSAddresses, error) {
	nics, err := p.hostOnlyNICs()
	if err != nil {
		return core.NFSAddresses{}, err
	}
	info, found, err := p.info(ctx)
	if err != nil {
		return core.NFSAddresses{}, err
	}
	if !found {
		return core.NFSAddresses{}, ErrNFSNoAddress.With("reason", "the machine does not exist")
	}
	d, err := p.driver(ctx)
	if err != nil {
		return core.NFSAddresses{}, err
	}
	adapters, err := d.HostOnlyInterfaces(ctx)
	if err != nil {
		return core.NFSAddresses{}, err
	}
	for _, n := range nics {
		for _, a := range adapters {
			host, err := netip.ParseAddr(a.IP)
			if a.Name != info.HostOnly[n.slot] || err != nil || !host.Is4() {
				continue
			}
			subnet, err := host.Prefix(netmaskOr(a.Netmask, 24))
			if err != nil {
				continue
			}
			subnet = subnet.Masked()
			if !n.dhcp && n.ip.IsValid() && subnet.Contains(n.ip) {
				return core.NFSAddresses{Host: host.String(), Machine: []string{n.ip.String()}}, nil
			}
			if n.dhcp {
				given, err := p.leased(ctx, subnet, host)
				if err != nil {
					return core.NFSAddresses{}, err
				}
				return core.NFSAddresses{Host: host.String(), Machine: []string{given}}, nil
			}
		}
	}
	return core.NFSAddresses{}, ErrNFSNoAddress.With("reason",
		"no host-only adapter of the machine has an IPv4 address in the network of this computer")
}

// leased asks the guest additions for the address of the machine in the subnet.
// The guest can say what it likes, so an address elsewhere is not taken.
func (p *provider) leased(ctx context.Context, subnet netip.Prefix, host netip.Addr) (string, error) {
	d, err := p.driver(ctx)
	if err != nil {
		return "", err
	}
	deadline := p.host.now().Add(addressWait)
	for {
		for i := range maxAdapters {
			text, err := d.GuestProperty(ctx, p.m.ID(), fmt.Sprintf("/VirtualBox/GuestInfo/Net/%d/V4/IP", i))
			if err != nil {
				return "", err
			}
			if a, err := netip.ParseAddr(text); err == nil && subnet.Contains(a) && a != host {
				return a.String(), nil
			}
		}
		if !p.host.now().Before(deadline) {
			return "", ErrNFSNoAddress.With("reason",
				"the guest additions did not say which address the machine got.\n"+
					"Give the private network a static address with \"ip\"")
		}
		if err := p.host.wait(ctx, p.host.poll); err != nil {
			return "", err
		}
	}
}

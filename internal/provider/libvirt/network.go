// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package libvirt

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

const (
	// roleManagement marks the network vgo reaches its machines through. It
	// gives them an address and the way out.
	roleManagement = "management"
	rolePrivate    = "private"
	// defaultPrivate is the subnet of a DHCP network that names none, as in
	// Vagrant.
	defaultPrivate = "192.168.56.0/24"
)

// managementSubnets are where the management network may be: the first one that
// nothing else uses.
func managementSubnets() []netip.Prefix {
	var out []netip.Prefix
	for third := byte(130); third < 200; third++ {
		out = append(out, netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 168, third, 0}), 24))
	}
	return out
}

// nic is one private network the configuration asks for.
type nic struct {
	index      int // 0 is the management network
	mac        string
	dhcp       bool
	autoConfig bool
	ip         netip.Addr // static
	subnet     netip.Prefix
}

// compileNetworks returns the adapters of the private networks. A value that
// cannot be used is the error; what is not supported was refused before.
func compileNetworks(cfg *config.Config) ([]nic, error) {
	out := []nic{}
	for _, n := range cfg.VM.Networks {
		if n.Type != config.PrivateNetwork {
			continue
		}
		invalid := func(format string, args ...any) error {
			return ErrNetworkInvalid.With("reason", fmt.Sprintf(format, args...)+place(n.Pos))
		}
		x := nic{index: len(out) + 1, autoConfig: n.AutoConfig.Or(true)}
		if n.MAC.V != "" && n.MAC.V != "auto" {
			mac, ok := config.NormalMAC(n.MAC.V)
			// The lowest bit of the first byte marks a group of adapters.
			if first, err := strconv.ParseUint(mac[:min(2, len(mac))], 16, 8); !ok || err != nil || first&1 == 1 {
				return nil, invalid("%q is not the hardware address of one adapter", n.MAC.V)
			}
			x.mac = strings.ToLower(mac)
		}
		if n.IP.V != "" {
			ip, err := netip.ParseAddr(n.IP.V)
			if err != nil || ip.Zone() != "" || ip.Is4In6() || ip.IsUnspecified() {
				return nil, invalid("%q is not an IPv4 or IPv6 address", n.IP.V)
			}
			x.ip = ip
		}
		switch kind := strings.ToLower(n.AddressType.V); kind {
		case "", "static":
		case "static6":
			if !x.ip.Is6() {
				return nil, invalid("type static6 needs an IPv6 address")
			}
		case "dhcp":
			x.dhcp = true
		default:
			return nil, invalid("type %q must be \"static\" or \"dhcp\"", n.AddressType.V)
		}
		if x.dhcp && x.ip.Is6() {
			return nil, invalid("DHCP only works with IPv4")
		}
		if !x.dhcp && !x.ip.IsValid() {
			return nil, invalid("a private network needs ip, or type: \"dhcp\"")
		}
		if x.dhcp && !x.ip.IsValid() {
			x.ip = netip.MustParsePrefix(defaultPrivate).Addr()
		}
		bits := 24
		if x.ip.Is6() {
			bits = 64
		}
		if n.Netmask.V != "" {
			var ok bool
			if bits, ok = netmaskBits(n.Netmask.V, x.ip.Is6()); !ok {
				return nil, invalid("%q is not a netmask", n.Netmask.V)
			}
		}
		most := 29 // room for the host, a few machines and a DHCP range
		if x.ip.Is6() {
			most = 120
		}
		if bits < 8 || bits > most {
			return nil, invalid("the netmask must have a length of 8 to %d", most)
		}
		x.subnet = netip.PrefixFrom(x.ip, bits).Masked()
		if !x.dhcp && (x.ip == hostAddress(x.subnet) || x.ip == x.subnet.Addr() || x.ip.Is4() && x.ip == lastAddress(x.subnet)) {
			return nil, invalid("the address %s belongs to this computer or to the network itself", x.ip)
		}
		for _, other := range out {
			if other.subnet.Overlaps(x.subnet) {
				return nil, invalid("%s is used by two private networks of one machine", x.subnet)
			}
		}
		out = append(out, x)
	}
	return out, nil
}

// netmaskBits reads a netmask written as "255.255.255.0" or as its length.
func netmaskBits(mask string, v6 bool) (int, bool) {
	if n, err := strconv.Atoi(mask); err == nil {
		return n, n > 0 && (n <= 32 || v6 && n <= 128)
	}
	a, err := netip.ParseAddr(mask)
	if err != nil || v6 || !a.Is4() {
		return 0, false
	}
	b := a.As4()
	ones, size := net.IPMask(b[:]).Size()
	return ones, size != 0 && ones > 0
}

// netmaskText writes the length of an IPv4 netmask the dotted way.
func netmaskText(bits int) string { return net.IP(net.CIDRMask(bits, 32)).String() }

// hostAddress is the address of this computer in a network: the first one.
func hostAddress(p netip.Prefix) netip.Addr { return p.Masked().Addr().Next() }

// lastAddress is the broadcast address of an IPv4 network.
func lastAddress(p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().As4()
	binary.BigEndian.PutUint32(b[:], binary.BigEndian.Uint32(b[:])|^uint32(0)>>p.Bits())
	return netip.AddrFrom4(b)
}

// macOf is the hardware address of an adapter: always the same for a machine, so
// that it keeps its address. 52:54:00 is the prefix of QEMU.
func macOf(uuid string, index int) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s %d", uuid, index))
	return fmt.Sprintf("525400%x", sum[:3])
}

func (n nic) address(uuid string) string {
	if n.mac != "" {
		return n.mac
	}
	return macOf(uuid, n.index)
}

// colons writes a hardware address the way libvirt does.
func colons(mac string) string {
	var parts []string
	for pair := range slices.Chunk([]byte(mac), 2) {
		parts = append(parts, string(pair))
	}
	return strings.Join(parts, ":")
}

// guestNetworks is what the guest is to set up.
func guestNetworks(uuid string, nics []nic) []core.GuestNetwork {
	var out []core.GuestNetwork
	for _, n := range nics {
		g := core.GuestNetwork{Interface: n.index, MAC: n.address(uuid), DHCP: n.dhcp, AutoConfig: n.autoConfig}
		switch {
		case n.dhcp:
		case n.ip.Is6():
			g.IP, g.IPv6, g.Prefix = n.ip.String(), true, n.subnet.Bits()
		default:
			g.IP, g.Netmask = n.ip.String(), netmaskText(n.subnet.Bits())
		}
		out = append(out, g)
	}
	return out
}

// subnets returns the addresses of a network of libvirt.
func (n network) subnets() []netip.Prefix {
	var out []netip.Prefix
	for _, ip := range n.IPs {
		a, err := netip.ParseAddr(ip.Address)
		if err != nil {
			continue
		}
		bits := ip.Prefix
		if bits == 0 && a.Is4() {
			var ok bool
			if bits, ok = netmaskBits(ip.Netmask, false); !ok {
				continue
			}
		}
		if p, err := a.Prefix(bits); err == nil && bits > 0 {
			out = append(out, p)
		}
	}
	return out
}

func (n network) hasDHCP() bool {
	return slices.ContainsFunc(n.IPs, func(ip netIP) bool { return ip.DHCP != nil && len(ip.DHCP.Ranges) > 0 })
}

// networks returns every network of libvirt.
func (v virsh) networks(ctx context.Context) ([]network, error) {
	names, err := v.lines(ctx, "net-list", "--all", "--name")
	if err != nil {
		return nil, fmt.Errorf("list the networks of libvirt: %w", err)
	}
	active, err := v.lines(ctx, "net-list", "--name")
	if err != nil {
		return nil, fmt.Errorf("list the networks of libvirt: %w", err)
	}
	var out []network
	for _, name := range names {
		name = strings.TrimSpace(name)
		var n network
		if err := v.read(ctx, &n, "net-dumpxml", arg("network", name), "--inactive"); err != nil {
			return nil, fmt.Errorf("read the network %q: %w", name, err)
		}
		n.active = slices.ContainsFunc(active, func(a string) bool { return strings.TrimSpace(a) == name })
		out = append(out, n)
	}
	return out, nil
}

func (v virsh) startNetwork(ctx context.Context, name string) error {
	_, err := v.run(ctx, nil, "net-start", arg("network", name))
	return err
}

// attachments makes sure that the networks of a machine are there and active,
// and returns the name of each: the management network, then one for every nic. A
// network that matches is used as it is; vgo never changes one. The caller holds
// the lock.
func (p *provider) attachments(ctx context.Context, v virsh, home string, nics []nic) ([]string, error) {
	all, err := v.networks(ctx)
	if err != nil {
		return nil, err
	}
	hosts, err := p.host.subnets()
	if err != nil {
		return nil, err
	}

	var names []string
	management, err := p.management(ctx, v, home, all, hosts, nics)
	if err != nil {
		return nil, err
	}
	names = append(names, management)
	for _, n := range nics {
		name, err := p.private(ctx, v, home, all, hosts, n)
		if err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, nil
}

func (p *provider) management(ctx context.Context, v virsh, home string, all []network, hosts []netip.Prefix, nics []nic) (string, error) {
	for _, n := range all {
		if !n.Metadata.marked(home, n.UUID) || n.Metadata.Owner.Role != roleManagement {
			continue
		}
		for _, subnet := range n.subnets() {
			for _, wanted := range nics {
				if subnet.Overlaps(wanted.subnet) {
					return "", ErrNetworkCollision.With("subnet", wanted.subnet).
						With("other", "the network vgo reaches its machines through ("+subnet.String()+")")
				}
			}
		}
		if !n.active {
			if err := v.startNetwork(ctx, n.Name); err != nil {
				return "", err
			}
		}
		return n.Name, nil
	}

	taken := slices.Clone(hosts)
	for _, n := range all {
		taken = append(taken, n.subnets()...)
	}
	for _, n := range nics {
		taken = append(taken, n.subnet)
	}
	for _, subnet := range managementSubnets() {
		if slices.ContainsFunc(taken, subnet.Overlaps) {
			continue
		}
		return p.createNetwork(ctx, v, home, network{
			Metadata: metadata{Owner: &owner{Role: roleManagement}},
			Forward:  &forward{Mode: "nat"},
			IPs:      []netIP{withDHCP(subnet)},
		})
	}
	return "", ErrNetworkInvalid.With("reason", "none of the networks 192.168.130.0/24 to 192.168.199.0/24 is free")
}

// withDHCP is this computer in a network, with addresses for the machines.
func withDHCP(subnet netip.Prefix) netIP {
	first := hostAddress(subnet)
	return netIP{
		Address: first.String(), Netmask: netmaskText(subnet.Bits()),
		DHCP: &dhcp{Ranges: []dhcpRange{{Start: first.Next().String(), End: lastAddress(subnet).Prev().String()}}},
	}
}

// private returns the network of the subnet of a nic, made if there is none.
func (p *provider) private(ctx context.Context, v virsh, home string, all []network, hosts []netip.Prefix, x nic) (string, error) {
	for _, n := range all {
		for _, subnet := range n.subnets() {
			switch {
			case !subnet.Overlaps(x.subnet):
				continue
			case subnet != x.subnet, n.Metadata.Owner != nil && n.Metadata.Owner.Role == roleManagement:
				return "", ErrNetworkCollision.With("subnet", x.subnet).
					With("other", fmt.Sprintf("the libvirt network '%s' (%s)", n.Name, subnet))
			case x.dhcp && !n.hasDHCP():
				return "", ErrNetworkInvalid.With("reason",
					fmt.Sprintf("the libvirt network '%s' has the subnet %s and no DHCP server", n.Name, subnet))
			case n.active:
				return n.Name, nil
			case !n.Metadata.marked(home, n.UUID):
				return "", ErrNetworkInactive.With("name", n.Name).With("uri", v.uri)
			}
			return n.Name, v.startNetwork(ctx, n.Name)
		}
	}
	for _, subnet := range hosts {
		if subnet.Overlaps(x.subnet) {
			return "", ErrNetworkCollision.With("subnet", x.subnet).
				With("other", "a network this computer is in ("+subnet.String()+")")
		}
	}
	made := network{Metadata: metadata{Owner: &owner{Role: rolePrivate}}}
	switch {
	case x.dhcp:
		made.IPs = []netIP{withDHCP(x.subnet)}
	case x.ip.Is6():
		made.IPs = []netIP{{Family: "ipv6", Address: hostAddress(x.subnet).String(), Prefix: x.subnet.Bits()}}
	default:
		made.IPs = []netIP{{Address: hostAddress(x.subnet).String(), Netmask: netmaskText(x.subnet.Bits())}}
	}
	// Names are answered by the management network.
	made.DNS = &dns{Enable: "no"}
	return p.createNetwork(ctx, v, home, made)
}

// createNetwork makes a network that is vgo's and starts it.
func (p *provider) createNetwork(ctx context.Context, v virsh, home string, n network) (string, error) {
	n.UUID = p.host.uuid()
	n.Name = "vgo-" + n.Metadata.Owner.Role + "-" + n.UUID[:8]
	n.Metadata.Owner.Home, n.Metadata.Owner.UUID = home, n.UUID
	p.m.UI().Detail(fmt.Sprintf("Creating the libvirt network '%s'...", n.Name))
	if err := v.define(ctx, n, "net-define"); err != nil {
		return "", fmt.Errorf("make a network: %w", err)
	}
	if err := v.startNetwork(ctx, n.Name); err != nil {
		if _, undo := v.run(context.WithoutCancel(ctx), nil, "net-undefine", arg("network", n.Name)); undo != nil {
			p.m.UI().Warn(fmt.Sprintf("vgo could not remove the network '%s' again: %v", n.Name, undo))
		}
		return "", fmt.Errorf("start the network: %w", err)
	}
	return n.Name, nil
}

// activate starts the networks of a machine that vgo made and that are not
// active, as after this computer was started again.
func (p *provider) activate(ctx context.Context, v virsh, uuid string) error {
	return p.locked(ctx, func(home string) error {
		d, err := v.domain(ctx, uuid)
		if err != nil {
			return err
		}
		all, err := v.networks(ctx)
		if err != nil {
			return err
		}
		for _, n := range all {
			if n.active || !d.uses(n.Name) {
				continue
			}
			if !n.Metadata.marked(home, n.UUID) {
				return ErrNetworkInactive.With("name", n.Name).With("uri", v.uri)
			}
			if err := v.startNetwork(ctx, n.Name); err != nil {
				return fmt.Errorf("start the network: %w", err)
			}
		}
		return nil
	})
}

// dropNetworks removes the networks this home made that no machine uses. except
// is a machine that is about to go. The caller holds the lock.
func (p *provider) dropNetworks(ctx context.Context, v virsh, home, except string) error {
	all, err := v.networks(ctx)
	if err != nil {
		return err
	}
	all = slices.DeleteFunc(all, func(n network) bool { return !n.Metadata.marked(home, n.UUID) })
	if len(all) == 0 {
		return nil
	}
	views, err := v.views(ctx, except)
	if err != nil {
		return err
	}
	for _, n := range all {
		if slices.ContainsFunc(views, func(d domainView) bool { return d.uses(n.Name) }) {
			continue
		}
		p.m.UI().Detail(fmt.Sprintf("Removing the libvirt network '%s'...", n.Name))
		if n.active {
			if _, err := v.run(ctx, nil, "net-destroy", arg("network", n.Name)); err != nil {
				return fmt.Errorf("stop a network: %w", err)
			}
		}
		if _, err := v.run(ctx, nil, "net-undefine", arg("network", n.Name)); err != nil {
			return fmt.Errorf("remove a network: %w", err)
		}
	}
	return nil
}

// views describes every machine of libvirt but one, as it is defined and, where
// it runs, as it is now.
func (v virsh) views(ctx context.Context, except string) ([]domainView, error) {
	uuids, err := v.domains(ctx)
	if err != nil {
		return nil, err
	}
	var out []domainView
	for _, uuid := range uuids {
		if uuid == except {
			continue
		}
		d, err := v.domain(ctx, uuid)
		if err != nil {
			return nil, err
		}
		var now domainView
		if err := v.read(ctx, &now, "dumpxml", arg("domain", uuid)); err != nil {
			return nil, fmt.Errorf("read the machine %s: %w", uuid, err)
		}
		out = append(out, d, now)
	}
	return out, nil
}

// address asks the DHCP server of the management network where the machine is,
// or returns "" while it does not know.
func (p *provider) address(ctx context.Context) (string, error) {
	rec, err := p.existing()
	if err != nil {
		return "", err
	}
	v, err := p.virsh(rec.URI)
	if err != nil {
		return "", err
	}
	d, err := v.domain(ctx, rec.UUID)
	if err != nil {
		return "", err
	}
	if len(d.Interfaces) == 0 {
		return "", nil
	}
	mac := colons(macOf(rec.UUID, 0))
	leases, err := v.lines(ctx, "net-dhcp-leases", arg("network", d.Interfaces[0].Source.Network), arg("mac", mac))
	if err != nil {
		return "", fmt.Errorf("ask for the address of the machine: %w", err)
	}
	return newestLease(leases, mac), nil
}

// newestLease picks the address of the lease that ends last. A line is the date
// and time it ends, the hardware address, "ipv4", the address with the length of
// its netmask, and what the machine calls itself, which is not trusted.
func newestLease(lines []string, mac string) string {
	var newest, address string
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 5 || !strings.EqualFold(f[2], mac) || f[3] != "ipv4" {
			continue
		}
		p, err := netip.ParsePrefix(f[4])
		if ends := f[0] + " " + f[1]; err == nil && ends > newest {
			newest, address = ends, p.Addr().String()
		}
	}
	return address
}

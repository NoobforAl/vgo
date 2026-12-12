// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/source"
)

// The ways an adapter is attached, as VBoxManage and network_adapter call them.
const (
	kindNAT      = "nat"
	kindHostOnly = "hostonly"
	kindBridged  = "bridged"
	kindInternal = "intnet"
)

// defaultIntNet is the internal network of an adapter that names none.
const defaultIntNet = "intnet"

// nic is one network adapter the configuration asks for.
type nic struct {
	slot    int
	kind    string
	mac     string // "" leaves the address VirtualBox chose
	nicType string // "" leaves the chip VirtualBox chose

	name   string   // the host-only adapter or internal network asked for
	bridge []string // the host adapters to bridge to, in the order preferred

	// The side of the guest. configure is false for NAT, which needs nothing.
	configure  bool
	autoConfig bool
	dhcp       bool
	// ip is the static address. With host-only DHCP it says which subnet the
	// adapter has, and may be unset.
	ip   netip.Addr
	bits int // the length of the netmask

	// Only for a host-only adapter and its DHCP server.
	adapterIP                    netip.Addr
	dhcpIP, dhcpLower, dhcpUpper netip.Addr
}

// dhcpSet reports whether the configuration describes the DHCP server.
func (n *nic) dhcpSet() bool {
	return n.dhcpIP.IsValid() || n.dhcpLower.IsValid() || n.dhcpUpper.IsValid()
}

// reportFunc names a setting that cannot be carried out.
type reportFunc func(pos source.Pos, format string, args ...any)

// compileNetworks returns the adapters the configuration asks for, in the order
// of their slots; slot 1 is always the NAT adapter. A setting vgo cannot carry
// out is given to unsupported. A value that cannot be used is the error.
//
// Unlike Vagrant, which lets one entry silently replace another, two entries for
// one slot are an error.
func compileNetworks(cfg *config.Config, unsupported reportFunc) ([]nic, error) {
	vm := &cfg.VM
	slots := map[int]nic{1: {slot: 1, kind: kindNAT}}
	defaultType := ""
	var adapters []config.NetworkAdapter
	if vb := vm.VirtualBox; vb != nil {
		defaultType, adapters = vb.DefaultNICType.V, vb.NetworkAdapters
	}

	taken := map[int]string{}
	for _, a := range adapters {
		what := "virtualbox.network_adapter " + strconv.Itoa(a.Slot)
		kind := strings.ToLower(a.Type)
		switch {
		case !slices.Contains([]string{kindNAT, kindHostOnly, kindBridged, kindInternal}, kind):
			unsupported(a.Pos, "%s of type %q", what, a.Type)
			continue
		case a.Slot == 1 && kind != kindNAT:
			unsupported(a.Pos, "%s of type %q: adapter 1 is the NAT adapter vgo connects through", what, a.Type)
			continue
		case a.Slot < 1 || a.Slot > maxAdapters:
			return nil, invalidNetwork(a.Pos, what, fmt.Sprintf("a machine has the adapters 1 to %d", maxAdapters))
		}
		options, ok := adapterOptions(kind, a, what, unsupported)
		if !ok {
			return nil, invalidNetwork(a.Pos, what, "an option has a value of the wrong kind")
		}
		n, err := compileNIC(kind, what, a.Pos, options, unsupported)
		if err != nil {
			return nil, err
		}
		n.slot = a.Slot
		slots[a.Slot] = n
		// The plain NAT adapter every configuration has was not asked for.
		if a.Slot != 1 {
			taken[a.Slot] = what
		}
	}

	type entry struct {
		n    *config.Network
		what string
	}
	var automatic []entry
	for _, n := range vm.Networks {
		if n.Type != config.PrivateNetwork && n.Type != config.PublicNetwork {
			continue
		}
		what := "config.vm.network " + strconv.Quote(n.Type)
		unsupportedNetworkOptions(n, what, unsupported)
		slot, ok := n.Adapter.Get()
		switch {
		case !ok:
			automatic = append(automatic, entry{n, what})
			continue
		case slot == 1:
			return nil, invalidNetwork(n.Adapter.Pos, what, "adapter 1 is the NAT adapter vgo connects through")
		case slot < 1 || slot > maxAdapters:
			return nil, invalidNetwork(n.Adapter.Pos, what, fmt.Sprintf("a machine has the adapters 1 to %d", maxAdapters))
		case taken[slot] != "":
			return nil, invalidNetwork(n.Adapter.Pos, what, fmt.Sprintf("adapter %d is already used by %s", slot, taken[slot]))
		}
		compiled, err := compileNIC(networkKind(n), what, n.Pos, n, unsupported)
		if err != nil {
			return nil, err
		}
		compiled.slot = slot
		slots[slot], taken[slot] = compiled, what
	}

	free := 2
	for _, e := range automatic {
		for free <= maxAdapters && taken[free] != "" {
			free++
		}
		if free > maxAdapters {
			return nil, ErrNetworkSlots
		}
		compiled, err := compileNIC(networkKind(e.n), e.what, e.n.Pos, e.n, unsupported)
		if err != nil {
			return nil, err
		}
		compiled.slot = free
		slots[free], taken[free] = compiled, e.what
	}

	out := make([]nic, 0, len(slots))
	for _, n := range slots {
		n.nicType = cmp.Or(n.nicType, defaultType)
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b nic) int { return a.slot - b.slot })
	return out, nil
}

// networkKind says how the adapter of a private or public network is attached.
func networkKind(n *config.Network) string {
	switch {
	case n.Type == config.PublicNetwork:
		return kindBridged
	case n.IntNet.V != "":
		return kindInternal
	}
	return kindHostOnly
}

// unsupportedNetworkOptions reports the options of a private or public network
// nothing carries out.
func unsupportedNetworkOptions(n *config.Network, what string, unsupported reportFunc) {
	if n.Hostname.V {
		unsupported(n.Hostname.Pos, "%s with hostname: true (vm.hostname works)", what)
	}
	if n.DefaultRoute.V {
		unsupported(n.DefaultRoute.Pos, "%s with use_dhcp_assigned_default_route", what)
	}
	if n.IP6.V != "" {
		unsupported(n.IP6.Pos, "%s with ip6 (an IPv6 address goes in ip)", what)
	}
	if len(n.Alias.V) > 0 {
		unsupported(n.Alias.Pos, "%s with alias", what)
	}
	if n.Subnet.V != "" {
		unsupported(n.Subnet.Pos, "%s with subnet", what)
	}
}

// adapterKeys are the options network_adapter takes for each type.
var adapterKeys = map[string][]string{
	kindNAT:     {"nic_type"},
	kindBridged: {"nic_type", "mac", "bridge", "ip", "netmask", "type", "auto_config"},
	kindHostOnly: {
		"nic_type", "mac", "ip", "netmask", "type", "auto_config",
		"name", "adapter_ip", "dhcp_ip", "dhcp_lower", "dhcp_upper",
	},
	kindInternal: {"nic_type", "mac", "ip", "netmask", "type", "auto_config", "intnet"},
}

// adapterOptions reads the options of a network_adapter call into the fields a
// vm.network has. It returns false for a value of the wrong kind.
func adapterOptions(kind string, a config.NetworkAdapter, what string, unsupported reportFunc) (*config.Network, bool) {
	out := &config.Network{}
	texts := map[string]*config.Value[string]{
		"nic_type": &out.NICType, "mac": &out.MAC, "ip": &out.IP, "netmask": &out.Netmask,
		"type": &out.AddressType, "name": &out.Name, "adapter_ip": &out.AdapterIP,
		"dhcp_ip": &out.DHCPIP, "dhcp_lower": &out.DHCPLower, "dhcp_upper": &out.DHCPUpper,
		"intnet": &out.IntNet,
	}
	for _, e := range a.Options {
		v := e.Value
		if !slices.Contains(adapterKeys[kind], e.Key) {
			unsupported(e.Pos, "%s: the option %q", what, e.Key)
			continue
		}
		if v.Kind == source.Null {
			continue
		}
		switch e.Key {
		case "auto_config":
			if v.Kind != source.Bool {
				return nil, false
			}
			out.AutoConfig = config.Value[bool]{State: config.Set, V: v.Bool, Pos: e.Pos}
		case "bridge":
			values := []source.Value{v}
			if v.Kind == source.List {
				values = v.List
			}
			var names []string
			for _, x := range values {
				if x.Kind != source.String {
					return nil, false
				}
				names = append(names, x.Str)
			}
			out.Bridge = config.Value[[]string]{State: config.Set, V: names, Pos: e.Pos}
		default:
			text := v.Str
			switch {
			case v.Kind == source.String || v.Kind == source.Symbol:
			case v.Kind == source.Int && e.Key == "netmask":
				text = strconv.FormatInt(v.Int, 10)
			case v.Kind == source.Bool && e.Key == "intnet":
				if text = ""; v.Bool {
					text = defaultIntNet
				}
			default:
				return nil, false
			}
			to := texts[e.Key]
			if to == nil {
				return nil, false
			}
			*to = config.Value[string]{State: config.Set, V: text, Pos: e.Pos}
		}
	}
	return out, true
}

var (
	macPattern     = regexp.MustCompile(`^[0-9a-fA-F]{12}$`)
	nicTypePattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]*$`)
)

// compileNIC checks the settings of one adapter. The result has no slot yet.
func compileNIC(kind, what string, pos source.Pos, n *config.Network, unsupported reportFunc) (nic, error) {
	out := nic{kind: kind, mac: n.MAC.V, nicType: n.NICType.V}
	invalid := func(format string, args ...any) (nic, error) {
		return nic{}, invalidNetwork(pos, what, fmt.Sprintf(format, args...))
	}
	if out.mac != "" && out.mac != "auto" && !macPattern.MatchString(out.mac) {
		return invalid("mac %q is not twelve hexadecimal digits", out.mac)
	}
	if out.nicType != "" && !nicTypePattern.MatchString(out.nicType) {
		return invalid("nic_type %q is not the name of a network chip", out.nicType)
	}
	if kind == kindNAT {
		return out, nil
	}
	out.configure, out.autoConfig = true, n.AutoConfig.Or(true)

	if kind != kindHostOnly {
		if n.Name.V != "" {
			return invalid("name only applies to a host-only network")
		}
		if n.AdapterIP.V != "" || n.DHCPIP.V != "" || n.DHCPLower.V != "" || n.DHCPUpper.V != "" {
			return invalid("adapter_ip and the dhcp_ options only apply to a host-only network")
		}
	}
	switch kind {
	case kindHostOnly:
		out.name = n.Name.V
	case kindInternal:
		out.name = cmp.Or(n.IntNet.V, defaultIntNet)
	case kindBridged:
		out.bridge = n.Bridge.V
	}
	if strings.ContainsFunc(out.name, unicode.IsControl) {
		return invalid("the name of the network has a control character")
	}

	if n.IP.V != "" {
		ip, err := netip.ParseAddr(n.IP.V)
		if err != nil || ip.Zone() != "" || ip.Is4In6() || ip.IsUnspecified() {
			return nic{}, ErrNetworkAddressInvalid.With("address", n.IP.V).With("mask", n.Netmask.V).
				With("error", "it is not an IPv4 or IPv6 address")
		}
		out.ip = ip
	}
	switch strings.ToLower(n.AddressType.V) {
	case "":
		out.dhcp = !out.ip.IsValid() && kind == kindBridged
	case "static":
	case "static6":
		if out.ip.IsValid() && !out.ip.Is6() {
			return invalid("type static6 needs an IPv6 address")
		}
	case "dhcp":
		out.dhcp = true
	case "dhcp6":
		unsupported(n.AddressType.Pos, "%s with type dhcp6: DHCP only works with IPv4", what)
		out.dhcp = true
	default:
		return invalid("type %q must be \"static\" or \"dhcp\"", n.AddressType.V)
	}
	if out.dhcp && out.ip.Is6() {
		unsupported(n.IP.Pos, "%s with DHCP and an IPv6 address: DHCP only works with IPv4", what)
	}
	if out.dhcp && out.ip.IsValid() && kind != kindHostOnly {
		return invalid("ip is not used with type dhcp")
	}
	if !out.dhcp && !out.ip.IsValid() && (kind == kindHostOnly || out.autoConfig) {
		return invalid("it needs ip, or type: \"dhcp\"")
	}

	out.bits = 24
	if out.ip.Is6() {
		out.bits = 64
	}
	if n.Netmask.V != "" {
		if !out.ip.IsValid() && kind != kindHostOnly {
			return invalid("netmask only applies to a static address")
		}
		bits, ok := netmaskBits(n.Netmask.V, out.ip.Is6())
		if !ok {
			return nic{}, ErrNetworkAddressInvalid.With("address", n.IP.V).With("mask", n.Netmask.V).
				With("error", "it is not a netmask")
		}
		out.bits = bits
	}

	for _, f := range []struct {
		option string
		value  string
		to     *netip.Addr
		dhcp   bool // only applies to a DHCP server
	}{
		{"adapter_ip", n.AdapterIP.V, &out.adapterIP, false},
		{"dhcp_ip", n.DHCPIP.V, &out.dhcpIP, true},
		{"dhcp_lower", n.DHCPLower.V, &out.dhcpLower, true},
		{"dhcp_upper", n.DHCPUpper.V, &out.dhcpUpper, true},
	} {
		if f.value == "" {
			continue
		}
		if f.dhcp && !out.dhcp {
			return invalid("%s only applies to type dhcp", f.option)
		}
		ip, err := netip.ParseAddr(f.value)
		if err != nil || ip.Zone() != "" || ip.Is4In6() || ip.Is6() != out.ip.Is6() {
			return invalid("%s %q is not an address of the same family as the network", f.option, f.value)
		}
		*f.to = ip
	}
	if out.dhcp && kind == kindHostOnly && !out.ip.Is6() && out.bits > 29 && !out.dhcpSet() {
		return invalid("the netmask leaves no addresses for a DHCP server")
	}
	return out, nil
}

// invalidNetwork names the entry that cannot be used and why.
func invalidNetwork(pos source.Pos, what, reason string) error {
	if pos.File != "" {
		what = fmt.Sprintf("%s (%s:%d)", what, pos.File, pos.Line)
	}
	return ErrNetworkInvalid.With("reason", what+": "+reason)
}

// netmaskBits reads a netmask written as "255.255.255.0" or as its length.
func netmaskBits(mask string, v6 bool) (int, bool) {
	most := 32
	if v6 {
		most = 128
	}
	if n, err := strconv.Atoi(mask); err == nil {
		return n, n >= 1 && n <= most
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
func netmaskText(bits int) string {
	return net.IP(net.CIDRMask(bits, 32)).String()
}

// inSubnet returns the address of an IPv4 subnet with the host part.
func inSubnet(p netip.Prefix, host uint32) netip.Addr {
	b := p.Masked().Addr().As4()
	binary.BigEndian.PutUint32(b[:], binary.BigEndian.Uint32(b[:])|host)
	return netip.AddrFrom4(b)
}

// firstAddress is the address the host itself gets: the network address with
// the last bit set.
func firstAddress(p netip.Prefix) netip.Addr {
	if p.Addr().Is4() {
		return inSubnet(p, 1)
	}
	b := p.Masked().Addr().As16()
	b[15] |= 1
	return netip.AddrFrom16(b)
}

// lastHost is the address before the broadcast address of an IPv4 subnet.
func lastHost(p netip.Prefix) netip.Addr {
	hosts := ^uint32(0) >> p.Bits()
	return inSubnet(p, hosts&^1)
}

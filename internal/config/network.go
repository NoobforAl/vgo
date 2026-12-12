// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// The network types.
const (
	ForwardedPort  = "forwarded_port"
	PrivateNetwork = "private_network"
	PublicNetwork  = "public_network"
)

// Network is one vm.network entry. Which options apply depends on Type.
type Network struct {
	Type string
	ID   string
	Pos  source.Pos

	Protocol    Value[string]
	Guest, Host Value[int]
	HostIP      Value[string]
	GuestIP     Value[string]
	AutoCorrect Value[bool]
	Disabled    Value[bool]

	Adapter      Value[int]
	AddressType  Value[string] // the "type" option: "static" or "dhcp"
	IP           Value[string]
	Netmask      Value[string]
	AdapterIP    Value[string]
	DHCPIP       Value[string]
	DHCPLower    Value[string]
	DHCPUpper    Value[string]
	Name         Value[string]
	MAC          Value[string]
	NICType      Value[string]
	AutoConfig   Value[bool]
	IntNet       Value[string]
	Bridge       Value[[]string]
	DefaultRoute Value[bool] // use_dhcp_assigned_default_route
	Hostname     Value[bool]
	IP6          Value[string]
	Alias        Value[[]string]
	Subnet       Value[string]

	// ProviderOptions are the "<provider>__<option>" entries. Those of the
	// active VirtualBox provider are already applied to the fields above.
	ProviderOptions []source.Entry
}

var networkFields = fields[Network]{
	key("protocol", func(n *Network) *Value[string] { return &n.Protocol }, readName),
	key("guest", func(n *Network) *Value[int] { return &n.Guest }, readInt),
	key("host", func(n *Network) *Value[int] { return &n.Host }, readInt),
	key("host_ip", func(n *Network) *Value[string] { return &n.HostIP }, readString),
	key("guest_ip", func(n *Network) *Value[string] { return &n.GuestIP }, readString),
	key("auto_correct", func(n *Network) *Value[bool] { return &n.AutoCorrect }, readBool),
	key("disabled", func(n *Network) *Value[bool] { return &n.Disabled }, readBool),
	key("adapter", func(n *Network) *Value[int] { return &n.Adapter }, readInt),
	key("type", func(n *Network) *Value[string] { return &n.AddressType }, readName),
	key("ip", func(n *Network) *Value[string] { return &n.IP }, readString),
	key("netmask", func(n *Network) *Value[string] { return &n.Netmask }, readText),
	key("adapter_ip", func(n *Network) *Value[string] { return &n.AdapterIP }, readString),
	key("dhcp_ip", func(n *Network) *Value[string] { return &n.DHCPIP }, readString),
	key("dhcp_lower", func(n *Network) *Value[string] { return &n.DHCPLower }, readString),
	key("dhcp_upper", func(n *Network) *Value[string] { return &n.DHCPUpper }, readString),
	key("name", func(n *Network) *Value[string] { return &n.Name }, readString),
	key("mac", func(n *Network) *Value[string] { return &n.MAC }, readString),
	key("nic_type", func(n *Network) *Value[string] { return &n.NICType }, readString),
	key("auto_config", func(n *Network) *Value[bool] { return &n.AutoConfig }, readBool),
	key("intnet", func(n *Network) *Value[string] { return &n.IntNet }, readIntNet),
	key("bridge", func(n *Network) *Value[[]string] { return &n.Bridge }, readStrings),
	key("use_dhcp_assigned_default_route", func(n *Network) *Value[bool] { return &n.DefaultRoute }, readBool),
	key("hostname", func(n *Network) *Value[bool] { return &n.Hostname }, readBool),
	key("ip6", func(n *Network) *Value[string] { return &n.IP6 }, readString),
	key("alias", func(n *Network) *Value[[]string] { return &n.Alias }, readStrings),
	key("subnet", func(n *Network) *Value[string] { return &n.Subnet }, readString),
}

// networkOptions lists which keys each type reads.
var networkOptions = map[string][]string{
	ForwardedPort: {
		"id", "protocol", "guest", "host", "host_ip", "guest_ip",
		"auto_correct", "disabled", "adapter", "hostname",
	},
	PrivateNetwork: {
		"id", "protocol", "adapter", "type", "ip", "netmask", "adapter_ip",
		"dhcp_ip", "dhcp_lower", "dhcp_upper", "name", "mac", "nic_type",
		"auto_config", "intnet", "hostname", "ip6", "alias", "subnet",
	},
	PublicNetwork: {
		"id", "protocol", "adapter", "type", "ip", "netmask", "name", "mac",
		"nic_type", "auto_config", "bridge", "use_dhcp_assigned_default_route",
		"hostname", "ip6", "alias", "subnet",
	},
}

// readIntNet reads virtualbox__intnet: true means the network named "intnet".
func readIntNet(v source.Value) (string, error) {
	if v.Kind == source.Bool {
		if v.Bool {
			return "intnet", nil
		}
		return "", nil
	}
	return readString(v)
}

func (d *decoder) network(vm *VM, c source.Call) {
	d.noBlock(c)
	d.maxArgs(c, 1)
	kind, ok := d.argName(c, 0, "a network type")
	if !ok {
		return
	}
	accepted, known := networkOptions[kind]
	if !known {
		d.errorf(c.Pos, "unknown network type %q; accepted: forwarded_port, private_network, public_network", kind)
		return
	}
	n := &Network{Type: kind, Pos: c.Pos}
	var err error
	for _, e := range c.Kwargs {
		if prefix, option, scoped := strings.Cut(e.Key, "__"); scoped {
			d.providerOption(n, accepted, prefix, option, e)
			continue
		}
		if !slices.Contains(accepted, e.Key) {
			d.errorf(e.Pos, "unknown option %q for %s; accepted: %s", e.Key, kind, strings.Join(accepted, ", "))
			continue
		}
		if e.Key == "id" { // not in the table: it is the entry's identity
			if e.Value.Kind != source.Null {
				if n.ID, err = readText(e.Value); err != nil {
					d.errorf(e.Pos, "%s.id: %v", kind, err)
				}
			}
			continue
		}
		assign(d, networkFields, n, kind, e.Key, e.Value, e.Pos)
	}
	if n.Protocol.State != Set {
		n.Protocol = set("tcp", c.Pos)
	}
	if n.ID == "" {
		if kind == ForwardedPort {
			host := ""
			if p, ok := n.Host.Get(); ok {
				host = strconv.Itoa(p)
			}
			n.ID = n.HostIP.V + n.Protocol.V + host
		} else {
			d.anonymous++
			n.ID = fmt.Sprintf("anonymous-%d", d.anonymous)
		}
	}
	// The same key twice in one block merges option by option.
	if old := vm.network(kind, n.ID); old != nil {
		networkFields.merge(old, n)
		old.ProviderOptions = append(slices.Clone(old.ProviderOptions), n.ProviderOptions...)
		return
	}
	vm.Networks = append(vm.Networks, n)
}

func (d *decoder) providerOption(n *Network, accepted []string, prefix, option string, e source.Entry) {
	switch prefix {
	case "virtualbox":
		if _, ok := networkFields.find(option); !ok || !slices.Contains(accepted, option) {
			d.errorf(e.Pos, "unknown option %q for %s", e.Key, n.Type)
			return
		}
		assign(d, networkFields, &Network{}, n.Type, option, e.Value, e.Pos) // checks the type only
	default:
		d.warnf(e.Pos, "network option %q is kept but not checked; it only applies to the %s provider", e.Key, strings.TrimSuffix(prefix, "_network"))
	}
	n.ProviderOptions = append(n.ProviderOptions, e)
}

func (v *VM) network(kind, id string) *Network {
	for _, n := range v.Networks {
		if n.Type == kind && n.ID == id {
			return n
		}
	}
	return nil
}

// mergeNetworks: an entry of a higher layer replaces the whole option set of the
// same type and ID, and keeps its position.
func (v *VM) mergeNetworks(src []*Network) {
	for _, n := range src {
		c := *n
		if old := v.network(n.Type, n.ID); old != nil {
			*old = c
			continue
		}
		v.Networks = append(v.Networks, &c)
	}
}

// implicitForward adds a default forwarded port unless its ID is taken.
func (v *VM) implicitForward(id string, guest, host int) {
	if v.network(ForwardedPort, id) != nil {
		return
	}
	none := source.Pos{}
	v.Networks = append(v.Networks, &Network{
		Type: ForwardedPort, ID: id,
		Protocol: set("tcp", none), Guest: set(guest, none), Host: set(host, none),
		HostIP: set("127.0.0.1", none), AutoCorrect: set(true, none),
	})
}

func (v *VM) finalizeNetworks(provider string) {
	if v.Communicator.V == "winrm" {
		v.implicitForward("winrm", 5985, 55985)
		v.implicitForward("winrm-ssl", 5986, 55986)
	}
	v.implicitForward("ssh", 22, 2222)

	for _, n := range v.Networks {
		if provider == "virtualbox" {
			for _, e := range n.ProviderOptions {
				if option, ok := strings.CutPrefix(e.Key, "virtualbox__"); ok {
					if f, found := networkFields.find(option); found {
						// A bad value was already reported while decoding.
						_ = f.set(n, e.Value, e.Pos)
					}
				}
			}
		}
		boolDefault(&n.Hostname, false)
		if n.Type == ForwardedPort {
			boolDefault(&n.AutoCorrect, false)
			boolDefault(&n.Disabled, false)
			fallback(&n.Adapter, 1)
		} else {
			boolDefault(&n.AutoConfig, true)
		}
	}
}

func (c *checker) networks(networks []*Network) {
	used := map[string]bool{}
	named := false
	for _, n := range networks {
		if n.Hostname.V {
			if named {
				c.errorf(n.Hostname.Pos, "only one network may set hostname")
			}
			if n.IP.State != Set {
				c.errorf(n.Hostname.Pos, "a network with hostname also needs ip")
			}
			named = true
		}
		switch n.Type {
		case ForwardedPort:
			c.forwardedPort(n, used)
		case PrivateNetwork:
			dhcp := n.AddressType.V == "dhcp"
			if n.AddressType.State == Set && !dhcp && n.IP.State != Set {
				c.errorf(n.Pos, "private_network with type %q needs ip", n.AddressType.V)
			}
			if ip := n.IP.V; !dhcp && (strings.HasSuffix(ip, ".1") || strings.HasSuffix(ip, ":1")) {
				c.warnf(n.IP.Pos, "private_network ip %s ends in 1, which usually belongs to the host and may cause network problems", ip)
			}
		}
	}
}

func (c *checker) forwardedPort(n *Network, used map[string]bool) {
	if n.Guest.State != Set || n.Host.State != Set {
		c.errorf(n.Pos, "forwarded_port needs both guest and host")
	}
	for name, p := range map[string]Value[int]{"guest": n.Guest, "host": n.Host} {
		if port, ok := p.Get(); ok && (port < 1 || port > 65535) {
			c.errorf(p.Pos, "forwarded_port %s port %d is not within 1..65535", name, port)
		}
	}
	if port, ok := n.Host.Get(); ok {
		k := fmt.Sprintf("%s %s %d", n.HostIP.V, n.Protocol.V, port)
		if used[k] {
			c.errorf(n.Pos, "host port %d (%s) is forwarded more than once", port, n.Protocol.V)
		}
		used[k] = true
	}
}

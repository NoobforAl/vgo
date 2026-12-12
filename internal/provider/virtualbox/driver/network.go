// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package driver

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

// HostOnlyInterface is an adapter of the host that only machines share with it.
type HostOnlyInterface struct {
	Name    string
	IP      string
	Netmask string
	IPv6    string
	// IPv6Prefix is the prefix length of IPv6, as digits.
	IPv6Prefix string
	Status     string
	// NetworkName is the name VirtualBox gives the network of the adapter.
	NetworkName string
}

// DHCPServer is a DHCP server VirtualBox runs for a host-only adapter.
type DHCPServer struct {
	// Interface is the name of the adapter the server belongs to.
	Interface string
	IP        string
	Netmask   string
	Lower     string
	Upper     string
	Enabled   bool
}

// BridgedInterface is an adapter of the host a machine can be bridged to.
type BridgedInterface struct {
	Name    string
	IP      string
	Netmask string
	Status  string
}

// HostOnlyInterfaces returns the host-only adapters.
func (d *Driver) HostOnlyInterfaces(ctx context.Context) ([]HostOnlyInterface, error) {
	out, err := d.retry(ctx, "list", "hostonlyifs")
	if err != nil {
		return nil, err
	}
	return parseHostOnlyInterfaces(out), nil
}

// DHCPServers returns the DHCP servers of host-only adapters.
func (d *Driver) DHCPServers(ctx context.Context) ([]DHCPServer, error) {
	out, err := d.retry(ctx, "list", "dhcpservers")
	if err != nil {
		return nil, err
	}
	return parseDHCPServers(out), nil
}

// BridgedInterfaces returns the adapters a machine can be bridged to.
func (d *Driver) BridgedInterfaces(ctx context.Context) ([]BridgedInterface, error) {
	out, err := d.retry(ctx, "list", "bridgedifs")
	if err != nil {
		return nil, err
	}
	return parseBridgedInterfaces(out), nil
}

var createdInterface = regexp.MustCompile(`(?m)^Interface '(.+)' was successfully created`)

// CreateHostOnly makes a new host-only adapter and returns its name. It is not
// retried: a second attempt could make a second adapter.
func (d *Driver) CreateHostOnly(ctx context.Context) (string, error) {
	args := []string{"hostonlyif", "create"}
	out, err := d.once(ctx, args...)
	if err != nil {
		return "", err
	}
	m := createdInterface.FindStringSubmatch(out)
	if m == nil {
		return "", ErrCommand.With("command", "VBoxManage "+strings.Join(args, " ")).
			With("stderr", "VirtualBox did not say which adapter it created: "+d.scrub(strings.TrimSpace(out)))
	}
	return m[1], nil
}

// ConfigureHostOnlyIPv4 gives a host-only adapter its address. vgo calls it only
// for an adapter it has just created.
func (d *Driver) ConfigureHostOnlyIPv4(ctx context.Context, name, ip, netmask string) error {
	_, err := d.retry(ctx, "hostonlyif", "ipconfig", name, "--ip", ip, "--netmask", netmask)
	return err
}

// ConfigureHostOnlyIPv6 is ConfigureHostOnlyIPv4 for an IPv6 address.
func (d *Driver) ConfigureHostOnlyIPv6(ctx context.Context, name, ip string, prefix int) error {
	_, err := d.retry(ctx, "hostonlyif", "ipconfig", name, "--ipv6", ip, "--netmasklengthv6", strconv.Itoa(prefix))
	return err
}

// CreateDHCPServer adds an enabled DHCP server to a host-only adapter that has
// none.
func (d *Driver) CreateDHCPServer(ctx context.Context, s DHCPServer) error {
	_, err := d.retry(ctx, "dhcpserver", "add", "--ifname", s.Interface,
		"--ip", s.IP, "--netmask", s.Netmask,
		"--lowerip", s.Lower, "--upperip", s.Upper, "--enable")
	return err
}

// records reads the "Key: value" blocks of "VBoxManage list". A line with the
// key first starts a block. Indented lines belong to a section inside one and
// are left out.
func records(output, first string) []map[string]string {
	var out []map[string]string
	for line := range strings.Lines(output) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if key == first {
			out = append(out, map[string]string{})
		}
		if len(out) > 0 {
			out[len(out)-1][key] = strings.TrimSpace(value)
		}
	}
	return out
}

func parseHostOnlyInterfaces(output string) []HostOnlyInterface {
	var out []HostOnlyInterface
	for _, r := range records(output, "Name") {
		out = append(out, HostOnlyInterface{
			Name: r["Name"], IP: r["IPAddress"], Netmask: r["NetworkMask"],
			IPv6: r["IPV6Address"], IPv6Prefix: r["IPV6NetworkMaskPrefixLength"],
			Status: r["Status"], NetworkName: r["VBoxNetworkName"],
		})
	}
	return out
}

// dhcpPrefix is what VirtualBox puts before the adapter in the name of a
// network.
const dhcpPrefix = "HostInterfaceNetworking-"

func parseDHCPServers(output string) []DHCPServer {
	var out []DHCPServer
	for _, r := range records(output, "NetworkName") {
		name, ok := strings.CutPrefix(r["NetworkName"], dhcpPrefix)
		if !ok {
			continue // a server of another kind of network
		}
		// Versions before 7 write some keys differently.
		either := func(a, b string) string {
			if v := r[a]; v != "" {
				return v
			}
			return r[b]
		}
		out = append(out, DHCPServer{
			Interface: name,
			IP:        either("Dhcpd IP", "IP"),
			Netmask:   r["NetworkMask"],
			Lower:     either("LowerIPAddress", "lowerIPAddress"),
			Upper:     either("UpperIPAddress", "upperIPAddress"),
			Enabled:   strings.EqualFold(r["Enabled"], "Yes"),
		})
	}
	return out
}

func parseBridgedInterfaces(output string) []BridgedInterface {
	var out []BridgedInterface
	for _, r := range records(output, "Name") {
		out = append(out, BridgedInterface{
			Name: r["Name"], IP: r["IPAddress"], Netmask: r["NetworkMask"], Status: r["Status"],
		})
	}
	return out
}

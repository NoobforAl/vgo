// SPDX-License-Identifier: MIT

package driver

import (
	"slices"
	"testing"
)

// As VirtualBox 7.2 prints them, with CRLF as on Windows.
const hostOnlyList = "Name:            VirtualBox Host-Only Ethernet Adapter\r\n" +
	"GUID:            786a77fe-2d91-4fd2-a298-6e3c4f322193\r\n" +
	"DHCP:            Disabled\r\n" +
	"IPAddress:       192.168.56.1\r\n" +
	"NetworkMask:     255.255.255.0\r\n" +
	"IPV6Address:     fe80::1\r\n" +
	"IPV6NetworkMaskPrefixLength: 64\r\n" +
	"Status:          Up\r\n" +
	"VBoxNetworkName: HostInterfaceNetworking-VirtualBox Host-Only Ethernet Adapter\r\n\r\n" +
	"Name:            vboxnet1\r\n" +
	"IPAddress:       10.0.0.1\r\n" +
	"NetworkMask:     255.255.0.0\r\n" +
	"IPV6Address:     \r\n" +
	"Status:          Down\r\n"

const dhcpList = "NetworkName:    HostInterfaceNetworking-VirtualBox Host-Only Ethernet Adapter\n" +
	"Dhcpd IP:       192.168.56.100\n" +
	"LowerIPAddress: 192.168.56.101\n" +
	"UpperIPAddress: 192.168.56.254\n" +
	"NetworkMask:    255.255.255.0\n" +
	"Enabled:        Yes\n" +
	"Global Configuration:\n" +
	"    minLeaseTime:     default\n" +
	"        1/legacy: 255.255.255.0\n" +
	"Groups:               None\n\n" +
	"NetworkName:    natnetwork\nDhcpd IP:       10.0.2.3\nEnabled:        Yes\n\n" +
	"NetworkName:    HostInterfaceNetworking-vboxnet0\n" +
	"IP:             192.168.57.2\n" +
	"lowerIPAddress: 192.168.57.3\n" +
	"upperIPAddress: 192.168.57.9\n" +
	"NetworkMask:    255.255.255.0\n" +
	"Enabled:        No\n"

func TestParseNetworkLists(t *testing.T) {
	gotHostOnly := parseHostOnlyInterfaces(hostOnlyList)
	wantHostOnly := []HostOnlyInterface{
		{
			Name: "VirtualBox Host-Only Ethernet Adapter", IP: "192.168.56.1", Netmask: "255.255.255.0",
			IPv6: "fe80::1", IPv6Prefix: "64", Status: "Up",
			NetworkName: "HostInterfaceNetworking-VirtualBox Host-Only Ethernet Adapter",
		},
		{Name: "vboxnet1", IP: "10.0.0.1", Netmask: "255.255.0.0", Status: "Down"},
	}
	if !slices.Equal(gotHostOnly, wantHostOnly) {
		t.Errorf("host-only = %+v", gotHostOnly)
	}

	gotDHCP := parseDHCPServers(dhcpList)
	wantDHCP := []DHCPServer{
		{
			Interface: "VirtualBox Host-Only Ethernet Adapter", IP: "192.168.56.100", Netmask: "255.255.255.0",
			Lower: "192.168.56.101", Upper: "192.168.56.254", Enabled: true,
		},
		{Interface: "vboxnet0", IP: "192.168.57.2", Netmask: "255.255.255.0", Lower: "192.168.57.3", Upper: "192.168.57.9"},
	}
	if !slices.Equal(gotDHCP, wantDHCP) {
		t.Errorf("DHCP = %+v", gotDHCP)
	}

	gotBridged := parseBridgedInterfaces(hostOnlyList)
	if len(gotBridged) != 2 || gotBridged[1] != (BridgedInterface{Name: "vboxnet1", IP: "10.0.0.1", Netmask: "255.255.0.0", Status: "Down"}) {
		t.Errorf("bridged = %+v", gotBridged)
	}
}

func TestParseInfoReadsAddressesAndShares(t *testing.T) {
	info := ParseInfo("nic1=\"nat\"\r\nmacaddress1=\"080027ABCDEF\"\r\n" +
		"SharedFolderNameMachineMapping1=\"vagrant\"\r\nSharedFolderPathMachineMapping1=\"C:\\x\"\r\n" +
		"SharedFolderNameTransientMapping1=\"temp\"\r\nSharedFolderNameMachineMapping2=\"a b\"\r\n")
	if info.MACs[1] != "080027ABCDEF" || !slices.Equal(info.Shares, []string{"vagrant", "a b"}) {
		t.Errorf("info = %+v", info)
	}
}

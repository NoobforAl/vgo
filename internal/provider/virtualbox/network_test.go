// SPDX-License-Identifier: MIT

package virtualbox

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
)

const (
	hostAdapter = "VirtualBox Host-Only Ethernet Adapter"

	// existingHostOnly and existingDHCP are printed as VirtualBox 7.2 does.
	existingHostOnly = "Name:            " + hostAdapter + "\n" +
		"DHCP:            Disabled\n" +
		"IPAddress:       192.168.56.1\n" +
		"NetworkMask:     255.255.255.0\n" +
		"IPV6Address:     fe80::1\n" +
		"IPV6NetworkMaskPrefixLength: 64\n" +
		"Status:          Up\n" +
		"VBoxNetworkName: HostInterfaceNetworking-" + hostAdapter + "\n\n"
)

func dhcpServer(enabled, ip, lower, upper string) string {
	return "NetworkName:    HostInterfaceNetworking-" + hostAdapter + "\n" +
		"Dhcpd IP:       " + ip + "\n" +
		"LowerIPAddress: " + lower + "\n" +
		"UpperIPAddress: " + upper + "\n" +
		"NetworkMask:    255.255.255.0\n" +
		"Enabled:        " + enabled + "\n" +
		"Global Configuration:\n    minLeaseTime:     default\n        1/legacy: 255.255.255.0\n" +
		"Groups:               None\n\n"
}

var installedDHCP = dhcpServer("Yes", "192.168.56.100", "192.168.56.101", "192.168.56.254")

func bridgedIf(name, ip, status string) string {
	return fmt.Sprintf("Name:            %s\nIPAddress:       %s\nNetworkMask:     255.255.255.0\n"+
		"Status:          %s\nVBoxNetworkName: HostInterfaceNetworking-%s\n\n", name, ip, status, name)
}

// networkedHost has one host-only adapter with its DHCP server and two bridged
// interfaces.
func networkedHost(t *testing.T, body string) *harness {
	t.Helper()
	h := newHarness(t, configured(body))
	h.vbox.hostOnly, h.vbox.dhcp = existingHostOnly, installedDHCP
	h.vbox.bridged = bridgedIf("eth0", "192.168.1.5", "Up") + bridgedIf("eth1", "192.168.2.5", "Up") +
		bridgedIf("wlan0", "192.168.56.7", "Down")
	h.addBox()
	return h
}

// inOrder fails unless each prefix is found after the one before it.
func inOrder(t *testing.T, lines []string, prefixes ...string) {
	t.Helper()
	at := 0
	for _, prefix := range prefixes {
		i := slices.IndexFunc(lines[at:], func(l string) bool { return strings.HasPrefix(l, prefix) })
		if i < 0 {
			t.Fatalf("%q is missing or too early in:\n%s", prefix, strings.Join(lines, "\n"))
		}
		at += i + 1
	}
}

const fullSetup = `
  config.vm.hostname = "web"
  config.vm.network "private_network", ip: "192.168.56.10"
  config.vm.network "private_network", type: "dhcp"
  config.vm.network "private_network", ip: "10.9.0.5", netmask: 16, virtualbox__intnet: "back"
  config.vm.network "public_network", bridge: "ETH1", mac: "0800270000CC", nic_type: "virtio"
  config.vm.provision "shell", inline: "true"`

func TestUpSetsUpNetworksFoldersAndProvisioning(t *testing.T) {
	h := networkedHost(t, fullSetup)
	m := h.up()
	id := m.ID()

	inOrder(t, h.vbox.ran(""),
		"provision check", "folders check", "import ", "folders prepare",
		"modifyvm "+id+" --nic2 none",
		"modifyvm "+id+" --nic1 nat --nic2 hostonly --hostonlyadapter2 "+hostAdapter+" --cableconnected2 on "+
			"--nic3 hostonly --hostonlyadapter3 "+hostAdapter+" --cableconnected3 on "+
			"--nic4 intnet --intnet4 back --cableconnected4 on "+
			"--nic5 bridged --bridgeadapter5 eth1 --cableconnected5 on --macaddress5 0800270000CC --nictype5 virtio",
		"startvm ", "guest hostname web", "guest networks", "folders enable", "provision run",
	)
	// What is there is used as it is.
	for _, prefix := range []string{"hostonlyif", "dhcpserver"} {
		if ran := h.vbox.ran(prefix); len(ran) != 0 {
			t.Errorf("ran %q", ran)
		}
	}
	want := []core.GuestNetwork{
		{Interface: 1, MAC: "080027ab0002", IP: "192.168.56.10", Netmask: "255.255.255.0", AutoConfig: true},
		{Interface: 2, MAC: "080027ab0003", DHCP: true, AutoConfig: true},
		{Interface: 3, MAC: "080027ab0004", IP: "10.9.0.5", Netmask: "255.255.0.0", AutoConfig: true},
		{Interface: 4, MAC: "0800270000cc", DHCP: true, AutoConfig: true},
	}
	if !slices.Equal(h.guest.networks, want) {
		t.Errorf("networks = %+v\nwant %+v", h.guest.networks, want)
	}
	if said := h.ui.Text(); !strings.Contains(said, "Using the DHCP server the network has already (192.168.56.101") {
		t.Errorf("output:\n%s", said)
	}
	target := h.folders.enabled[0]
	if target.SSH == nil || target.SSH.Port != 2222 || target.Guest == nil || target.Communicator == nil {
		t.Errorf("folders enabled with %+v", target)
	}
	if !slices.Equal(modes(h.provisioning.requests), []core.ProvisionMode{core.ProvisionAuto}) {
		t.Errorf("requests = %+v", h.provisioning.requests)
	}
}

func modes(requests []core.ProvisionRequest) []core.ProvisionMode {
	var out []core.ProvisionMode
	for _, r := range requests {
		out = append(out, r.Mode)
	}
	return out
}

func TestUpMakesAHostOnlyNetworkWhenNoneMatches(t *testing.T) {
	h := networkedHost(t, `
  config.vm.network "private_network", ip: "192.168.58.10"
  config.vm.network "private_network", type: "dhcp", ip: "192.168.58.20"`)
	id := h.up().ID()

	want := []string{
		"hostonlyif create",
		"hostonlyif ipconfig vboxnet9 --ip 192.168.58.1 --netmask 255.255.255.0",
	}
	if ran := h.vbox.ran("hostonlyif"); !slices.Equal(ran, want) {
		t.Errorf("ran %q, want %q", ran, want)
	}
	want = []string{"dhcpserver add --ifname vboxnet9 --ip 192.168.58.2 --netmask 255.255.255.0 " +
		"--lowerip 192.168.58.3 --upperip 192.168.58.254 --enable"}
	if ran := h.vbox.ran("dhcpserver"); !slices.Equal(ran, want) {
		t.Errorf("ran %q, want %q", ran, want)
	}
	index(t, h.vbox.changes(), "modifyvm "+id+" --nic1 nat --nic2 hostonly --hostonlyadapter2 vboxnet9")
}

func TestUpSaysThatMakingANetworkNeedsAnAdministrator(t *testing.T) {
	h := networkedHost(t, `config.vm.network "private_network", ip: "192.168.58.10"`)
	h.vbox.createFails = true
	_, err := h.run("up")
	if !errors.Is(err, ErrHostOnlyCreate) || !errors.Is(err, driver.ErrCommand) ||
		!strings.Contains(err.Error(), "administrator") {
		t.Fatalf("up = %v", err)
	}
	if ran := h.vbox.ran("hostonlyif"); len(ran) != 1 {
		t.Errorf("creating is not repeated: %q", ran)
	}
	if left := h.vbox.machines(); len(left) != 0 {
		t.Errorf("left over: %+v", left)
	}
}

func TestUpNeverChangesADHCPServer(t *testing.T) {
	const dhcp = `config.vm.network "private_network", type: "dhcp"`
	exact := dhcp + `, dhcp_ip: "192.168.56.100", dhcp_lower: "192.168.56.101", dhcp_upper: "192.168.56.254"`
	tests := []struct {
		name, body, server string
		works              bool
	}{
		{"the one of the installation", dhcp, installedDHCP, true},
		{"exactly the one asked for", exact, installedDHCP, true},
		{"another range than asked for", dhcp + `, dhcp_lower: "192.168.56.50"`, installedDHCP, false},
		{"disabled", exact, dhcpServer("No", "192.168.56.100", "192.168.56.101", "192.168.56.254"), false},
		{"of another subnet", dhcp, dhcpServer("Yes", "10.0.0.2", "10.0.0.3", "10.0.0.9"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := networkedHost(t, tt.body)
			h.vbox.dhcp = tt.server
			_, err := h.run("up")
			if tt.works != (err == nil) || (err != nil && !errors.Is(err, ErrNetworkDHCPAttached)) {
				t.Fatalf("up = %v", err)
			}
			if ran := h.vbox.ran("dhcpserver"); len(ran) != 0 {
				t.Errorf("ran %q", ran)
			}
		})
	}
}

func TestUpRefusesAHostOnlyNetworkThatCannotWork(t *testing.T) {
	tests := []struct {
		name, body, netConf, os string
		want                    error
	}{
		{"unknown name", `config.vm.network "private_network", ip: "192.168.56.10", name: "nope"`, "", "linux", ErrNetworkNotFound},
		{"collision", `config.vm.network "private_network", ip: "192.168.1.200"`, "* 192.168.0.0/16", "linux", ErrNetworkCollision},
		{"range", `config.vm.network "private_network", ip: "10.1.1.10"`, "", "linux", ErrHostSubnet},
		{"range of the file", `config.vm.network "private_network", ip: "192.168.56.10"`, "* 10.0.0.0/8 fd00::/8\n", "linux", ErrHostSubnet},
		{"allowed by the file", `config.vm.network "private_network", ip: "10.1.1.10"`, "# x\n* 10.0.0.0/8\n", "linux", nil},
		{"Windows has no ranges", `config.vm.network "private_network", ip: "10.1.1.10"`, "", "windows", nil},
		{"by the name of its network", `config.vm.network "private_network", ip: "192.168.56.10", name: "HostInterfaceNetworking-` + hostAdapter + `"`, "", "linux", nil},
		{"macOS with VirtualBox 7", `config.vm.network "private_network", ip: "192.168.56.10"`, "", "darwin", ErrUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := networkedHost(t, tt.body)
			h.netConf, h.os = tt.netConf, tt.os
			_, err := h.run("up")
			if !errors.Is(err, tt.want) {
				t.Errorf("up = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestUpChoosesABridge(t *testing.T) {
	const public = `config.vm.network "public_network"`
	t.Run("asked until the answer is one of them", func(t *testing.T) {
		h := networkedHost(t, public)
		h.ui.Answers = []string{"9", "2"}
		id := h.up().ID()
		index(t, h.vbox.changes(), "modifyvm "+id+" --nic1 nat --nic2 bridged --bridgeadapter2 eth1")
		if said := h.ui.Text(); !strings.Contains(said, "1) eth0") || strings.Contains(said, "wlan0") {
			t.Errorf("output:\n%s", said)
		}
	})
	t.Run("no answer", func(t *testing.T) {
		h := networkedHost(t, public)
		if _, err := h.run("up"); !errors.Is(err, ErrBridge) || !strings.Contains(err.Error(), "2) eth1") {
			t.Errorf("up = %v", err)
		}
	})
	t.Run("the only one", func(t *testing.T) {
		h := networkedHost(t, public+`, bridge: "gone"`)
		h.vbox.bridged = bridgedIf("eth7", "192.168.7.1", "Up")
		id := h.up().ID()
		index(t, h.vbox.changes(), "modifyvm "+id+" --nic1 nat --nic2 bridged --bridgeadapter2 eth7")
		if said := h.ui.Text(); !strings.Contains(said, "Specific bridge 'gone' not found") {
			t.Errorf("output:\n%s", said)
		}
	})
	t.Run("none", func(t *testing.T) {
		h := networkedHost(t, public)
		h.vbox.bridged = ""
		if _, err := h.run("up"); !errors.Is(err, ErrBridge) {
			t.Errorf("up = %v", err)
		}
	})
}

func compiled(t *testing.T, body string) ([]nic, []string, error) {
	t.Helper()
	h := newHarness(t, configured(body))
	var refused []string
	nics, err := compileNetworks(h.machine().Config(), func(_ source.Pos, format string, args ...any) {
		refused = append(refused, fmt.Sprintf(format, args...))
	})
	return nics, refused, err
}

func TestCompileNetworksGivesOutSlots(t *testing.T) {
	nics, refused, err := compiled(t, `
  config.vm.network "private_network", ip: "192.168.56.10"
  config.vm.network "public_network", adapter: 4
  config.vm.network "private_network", type: "dhcp", virtualbox__intnet: true
  config.vm.provider "virtualbox" do |vb|
    vb.default_nic_type = "82540EM"
    vb.network_adapter 2, "nat", nic_type: "virtio"
    vb.network_adapter 3, "hostonly", ip: "fd00::5", netmask: 80, auto_config: false
  end`)
	if err != nil || len(refused) != 0 {
		t.Fatal(err, refused)
	}
	var got []string
	for _, n := range nics {
		got = append(got, fmt.Sprintf("%d %s %s %s/%d dhcp=%t guest=%t,%t %s",
			n.slot, n.kind, n.nicType, n.ip, n.bits, n.dhcp, n.configure, n.autoConfig, n.name))
	}
	want := []string{
		"1 nat 82540EM invalid IP/0 dhcp=false guest=false,false ",
		"2 nat virtio invalid IP/0 dhcp=false guest=false,false ",
		"3 hostonly 82540EM fd00::5/80 dhcp=false guest=true,false ",
		"4 bridged 82540EM invalid IP/24 dhcp=true guest=true,true ",
		"5 hostonly 82540EM 192.168.56.10/24 dhcp=false guest=true,true ",
		"6 intnet 82540EM invalid IP/24 dhcp=true guest=true,true intnet",
	}
	if !slices.Equal(got, want) {
		t.Errorf("adapters:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCompileNetworksRefusesBadValues(t *testing.T) {
	private := func(options string) string { return `config.vm.network "private_network", ` + options }
	many := ""
	for i := range 8 {
		many += fmt.Sprintf("config.vm.network \"private_network\", ip: \"192.168.56.%d\"\n", i+10)
	}
	tests := map[string]struct {
		body string
		want error
		says string
	}{
		"no room":           {many, ErrNetworkSlots, ""},
		"adapter of NAT":    {private(`ip: "192.168.56.10", adapter: 1`), ErrNetworkInvalid, "NAT adapter"},
		"adapter too high":  {private(`ip: "192.168.56.10", adapter: 9`), ErrNetworkInvalid, "1 to 8"},
		"adapter twice":     {private(`ip: "192.168.56.10", adapter: 3`) + "\n" + private(`type: "dhcp", adapter: 3`), ErrNetworkInvalid, "already used"},
		"mac":               {private(`ip: "192.168.56.10", mac: "--nic1"`), ErrNetworkInvalid, "hexadecimal"},
		"nic type":          {private(`ip: "192.168.56.10", nic_type: "--x"`), ErrNetworkInvalid, "nic_type"},
		"address":           {private(`ip: "web.local"`), ErrNetworkAddressInvalid, "web.local"},
		"netmask":           {private(`ip: "192.168.56.10", netmask: "255.0.255.0"`), ErrNetworkAddressInvalid, "netmask"},
		"no address":        {`config.vm.network "private_network"`, ErrNetworkInvalid, "needs ip"},
		"type":              {private(`type: "bogus", ip: "192.168.56.10"`), ErrNetworkInvalid, "bogus"},
		"server of static":  {private(`ip: "192.168.56.10", dhcp_ip: "192.168.56.2"`), ErrNetworkInvalid, "dhcp_ip"},
		"name of a bridge":  {`config.vm.network "public_network", name: "x"`, ErrNetworkInvalid, "host-only"},
		"no room for DHCP":  {private(`type: "dhcp", netmask: "255.255.255.252"`), ErrNetworkInvalid, "DHCP"},
		"name with newline": {private(`ip: "192.168.56.10", virtualbox__intnet: "a\nb"`), ErrNetworkInvalid, "control"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, _, err := compiled(t, tt.body)
			if !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.says) {
				t.Errorf("compileNetworks = %v, want %v saying %q", err, tt.want, tt.says)
			}
		})
	}
}

func TestGuestNetworksCountsTheEnabledAdapters(t *testing.T) {
	info := driver.ParseInfo("nic1=\"nat\"\nnic2=\"none\"\nnic3=\"hostonly\"\nmacaddress3=\"0800270000AB\"\n")
	nics, _, err := compiled(t, `config.vm.network "private_network", ip: "fd00::5", adapter: 3`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := guestNetworks(info, nics)
	want := []core.GuestNetwork{{Interface: 1, MAC: "0800270000ab", IP: "fd00::5", IPv6: true, Prefix: 64, AutoConfig: true}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("guestNetworks = %+v, %v", got, err)
	}
	if _, err := guestNetworks(driver.ParseInfo("nic1=\"nat\"\n"), nics); !errors.Is(err, ErrNetworkInvalid) {
		t.Errorf("a missing adapter: %v", err)
	}
}

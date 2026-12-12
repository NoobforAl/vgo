package guest

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
)

var update = flag.Bool("update", false, "write the golden files")

// golden compares got with testdata/name.golden.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs; got:\n%s", path, got)
	}
}

var (
	dhcp     = core.GuestNetwork{Interface: 1, MAC: "080027000001", DHCP: true, AutoConfig: true}
	static   = core.GuestNetwork{Interface: 2, MAC: "080027000002", IP: "192.168.56.10", Netmask: "255.255.255.0", AutoConfig: true}
	static6  = core.GuestNetwork{Interface: 3, MAC: "080027000003", IP: "fde4:8dba:82e1::0010", IPv6: true, Prefix: 64, AutoConfig: true}
	alone    = core.GuestNetwork{Interface: 4, MAC: "080027000004", DHCP: true}
	networks = []core.GuestNetwork{dhcp, static, static6, alone}
)

// listing is what the guest prints for its interfaces: the NAT adapter, the
// others in another order than their adapters, and a bridge with the address of
// one of them.
const listing = `br0 0 08:00:27:00:00:02
eth0 1 08:00:27:aa:aa:aa
eth3 1 08:00:27:00:00:01
eth1 1 08:00:27:00:00:02
eth2 1 08:00:27:00:00:03
lo 0 00:00:00:00:00:00
`

func configure(t *testing.T, name string, c *fake, list []core.GuestNetwork) error {
	t.Helper()
	return named(t, name).(core.NetworkConfigurer).ConfigureNetworks(t.Context(), c, list)
}

func TestTemplates(t *testing.T) {
	kinds := []string{"dhcp", "static", "static6"}
	links := map[string]link{}
	for i, n := range []core.GuestNetwork{dhcp, static, static6} {
		l, err := checkNetwork(n)
		if err != nil {
			t.Fatal(err)
		}
		l.Device = []string{"eth1", "eth2", "eth3"}[i]
		links[kinds[i]] = l
		if l.kind() != kinds[i] {
			t.Errorf("kind %s, want %s", l.kind(), kinds[i])
		}
	}
	managed := func(l link) link {
		l.Managed = true
		return l
	}
	for _, kind := range kinds {
		for _, template := range []string{"ifupdown", "ifcfg_redhat", "ifcfg_suse", "netctl"} {
			got, err := render(template+"_"+kind, links[kind])
			if err != nil {
				t.Fatal(err)
			}
			golden(t, template+"_"+kind, got)
		}
		for _, template := range []string{"networkd", "networkmanager"} {
			got, err := render(template, links[kind])
			if err != nil {
				t.Fatal(err)
			}
			golden(t, template+"_"+kind, got)
		}
	}
	got, err := render("ifcfg_redhat_static", managed(links["static"]))
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "ifcfg_redhat_static_managed", got)
	got, err = render("netplan", struct {
		Renderer string
		Links    []link
	}{"networkd", []link{links["dhcp"], links["static"], links["static6"]}})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "netplan", got)
}

// The whole of what each system is asked to do.
func TestConfigureNetworks(t *testing.T) {
	list := rule{when: "/sys/class/net", stdout: listing}
	// no makes the commands with the text fail.
	no := func(texts ...string) []rule {
		rules := []rule{list}
		for _, text := range texts {
			rules = append(rules, rule{when: text, status: 1})
		}
		return rules
	}
	box := "auto lo\niface lo inet loopback\n\nauto eth0\niface eth0 inet dhcp\n" +
		"#VAGRANT-BEGIN\nauto eth9\niface eth9 inet dhcp\n#VAGRANT-END\n" +
		"#VAGRANT-BEGIN\nauto eth8\n#VAGRANT-END\n"
	for name, test := range map[string]struct {
		guest string
		rules []rule
	}{
		"alpine":           {Alpine, []rule{list, {when: "cat /etc/network/interfaces", stdout: box}}},
		"debian_netplan":   {Ubuntu, []rule{list, {when: "nmcli -t d show", status: 1}}},
		"debian_netplannm": {Ubuntu, []rule{list, {when: "is-active systemd-networkd", status: 3}}},
		"debian_networkd":  {Debian, no("command -v netplan")},
		"debian_ifupdown":  {Debian, no("grep -q systemd")},
		"redhat_ifcfg":     {CentOS, []rule{list, {when: "nmcli -t d show 'eth1'", status: 1}}},
		"redhat_nm":        {Fedora, append(no("ifcfg-*"), rule{when: "UUID,DEVICE", stdout: "u-1:eth0\nu-2:eth1\nu-3:\n"})},
		"amazon_networkd":  {Amazon, no("command -v netplan")},
		"suse_ifcfg":       {SUSE, append(no("is-active NetworkManager"), rule{when: "grep -l", stdout: "/etc/sysconfig/network/ifcfg-eth9\n"})},
		"arch_netctl": {Arch, append(no("is-active"), rule{when: "grep -l",
			stdout: "/etc/netctl/eth9\n"})},
		"arch_networkd": {Arch, no("is-active NetworkManager")},
	} {
		t.Run(name, func(t *testing.T) {
			c := machine(t, test.rules...)
			if err := configure(t, test.guest, c, networks); err != nil {
				t.Fatal(err)
			}
			// Neither the NAT adapter nor one with auto_config false.
			for _, never := range []string{"eth0'", "'eth0", "ifcfg-eth0", "eth4", "08:00:27:00:00:04"} {
				c.absent("ifdown "+never, "ifup "+never, "flush dev "+never, never+".nmconnection")
			}
			golden(t, "commands_"+name, c.all()+"\n")
		})
	}
}

// What a run wrote is what the next run finds and replaces: the file does not
// grow.
func TestIfupdownReplaces(t *testing.T) {
	const own = "auto eth0\niface eth0 inet dhcp\n"
	written := func(content string, list []core.GuestNetwork) (*fake, string) {
		c := machine(t,
			rule{when: "/sys/class/net", stdout: listing},
			rule{when: "cat /etc/network/interfaces", stdout: content})
		if err := configure(t, Alpine, c, list); err != nil {
			t.Fatal(err)
		}
		for _, command := range c.asked {
			_, after, found := strings.Cut(command, "\nprintf '%s' ")
			if !found {
				continue
			}
			file, _, _ := strings.Cut(after, "' > '/etc/network/interfaces'")
			return c, strings.ReplaceAll(strings.TrimPrefix(file, "'"), `'\''`, "'")
		}
		return c, content
	}
	_, first := written(own, networks)
	if !strings.HasPrefix(first, own) || strings.Count(first, "#VAGRANT-BEGIN") != 3 {
		t.Fatalf("first run:\n%s", first)
	}
	if _, second := written(first, networks); second != first {
		t.Errorf("second run:\n%s\nfirst:\n%s", second, first)
	}
	// Fewer networks: the blocks that are gone leave nothing behind.
	if _, fewer := written(first, []core.GuestNetwork{alone}); fewer != own {
		t.Errorf("without networks:\n%q", fewer)
	}
	// Nothing to set up and nothing written before: the file stays untouched.
	c, _ := written(own, []core.GuestNetwork{alone})
	c.expect("sudo: test ! -e /etc/network/interfaces || cat /etc/network/interfaces")

	bad := machine(t, rule{when: "cat /etc/network/interfaces", stdout: "#VAGRANT-BEGIN\nauto eth1\n"})
	if err := configure(t, Alpine, bad, nil); !errors.Is(err, ErrNetworkUnsupported) {
		t.Error(err)
	}
	bad.absent("printf", "ifdown")
}

func TestIfupTriesAgain(t *testing.T) {
	list := rule{when: "/sys/class/net", stdout: listing}
	once := machine(t, list, rule{when: "ifup 'eth3'", status: 1, times: 1})
	if err := configure(t, Alpine, once, []core.GuestNetwork{dhcp}); err != nil {
		t.Fatal(err)
	}
	always := machine(t, list, rule{when: "ifup 'eth3'", status: 1, stderr: "no lease"})
	err := configure(t, Alpine, always, []core.GuestNetwork{dhcp})
	if !errors.Is(err, ErrCommand) || !strings.Contains(err.Error(), "no lease") {
		t.Fatal(err)
	}
}

func TestNetworkValues(t *testing.T) {
	change := func(n core.GuestNetwork, edit func(*core.GuestNetwork)) core.GuestNetwork {
		edit(&n)
		return n
	}
	for name, list := range map[string][]core.GuestNetwork{
		"the NAT adapter":   {change(dhcp, func(n *core.GuestNetwork) { n.Interface = 0 })},
		"a negative one":    {change(dhcp, func(n *core.GuestNetwork) { n.Interface = -1 })},
		"no address":        {change(dhcp, func(n *core.GuestNetwork) { n.MAC = "" })},
		"a bad address":     {change(dhcp, func(n *core.GuestNetwork) { n.MAC = "08002700000;" })},
		"twice":             {dhcp, change(static, func(n *core.GuestNetwork) { n.Interface = 1 })},
		"a bad ip":          {change(static, func(n *core.GuestNetwork) { n.IP = "1.2.3.4\nup reboot" })},
		"no ip":             {change(static, func(n *core.GuestNetwork) { n.IP = "" })},
		"a zone":            {change(static6, func(n *core.GuestNetwork) { n.IP = "fe80::1%$(reboot)" })},
		"the wrong version": {change(static, func(n *core.GuestNetwork) { n.IP = "fd00::1" })},
		"no netmask":        {change(static, func(n *core.GuestNetwork) { n.Netmask = "" })},
		"a netmask of zero": {change(static, func(n *core.GuestNetwork) { n.Netmask = "0.0.0.0" })},
		"a netmask of gaps": {change(static, func(n *core.GuestNetwork) { n.Netmask = "255.0.255.0" })},
		"no prefix":         {change(static6, func(n *core.GuestNetwork) { n.Prefix = 0 })},
		"a long prefix":     {change(static6, func(n *core.GuestNetwork) { n.Prefix = 129 })},
		"DHCP for IPv6":     {change(dhcp, func(n *core.GuestNetwork) { n.IPv6 = true })},
	} {
		c := machine(t)
		if err := configure(t, Alpine, c, list); !errors.Is(err, ErrNetwork) {
			t.Errorf("%s: %v", name, err)
		}
		c.expect()
	}
	for mask, prefix := range map[string]int{"255.255.255.255": 32, "255.255.0.0": 16, "128.0.0.0": 1} {
		l, err := checkNetwork(change(static, func(n *core.GuestNetwork) { n.Netmask = mask }))
		if err != nil || l.Prefix != prefix {
			t.Errorf("%s: %d %v", mask, l.Prefix, err)
		}
	}
}

func TestFindDevices(t *testing.T) {
	for name, test := range map[string]struct {
		listing string
		want    string
	}{
		"the device, not the bridge": {"br0 0 08:00:27:00:00:01\nenp0s8 1 08:00:27:00:00:01\n", "enp0s8"},
		"no device link":             {"eth1 0 08:00:27:00:00:01\n", "eth1"},
		"upper case":                 {"eth1 1 08:00:27:00:00:01\n", "eth1"},
		"none":                       {"eth0 1 08:00:27:aa:aa:aa\n", ""},
		"two":                        {"eth1 1 08:00:27:00:00:01\neth2 1 08:00:27:00:00:01\n", ""},
		"a name not to trust":        {"a;reboot 1 08:00:27:00:00:01\n", ""},
	} {
		links := []link{{MAC: "08:00:27:00:00:01"}}
		err := findDevices(t.Context(), machine(t, rule{when: "/sys", stdout: test.listing}), links)
		if test.want == "" && !errors.Is(err, ErrInterface) || test.want != "" && err != nil || links[0].Device != test.want {
			t.Errorf("%s: %q %v", name, links[0].Device, err)
		}
	}
}

// Every system removes what it wrote when the last network goes.
func TestNetworksRemoved(t *testing.T) {
	written := rule{when: "grep -l", stdout: "/etc/x/ifcfg-eth1\n"}
	for name, test := range map[string]struct {
		guest string
		rules []rule
		want  []string
	}{
		"netplan":  {Ubuntu, nil, []string{"rm -f /etc/netplan/50-vagrant.yaml && netplan apply"}},
		"networkd": {Debian, []rule{{when: "command -v netplan", status: 1}}, []string{"rm -f /etc/systemd/network/*-vagrant-*.network", "networkctl reload"}},
		"ifcfg":    {CentOS, []rule{written}, []string{"rm -f -- '/etc/x/ifcfg-eth1'", "nmcli c reload"}},
		"nm":       {Fedora, []rule{written, {when: "ifcfg-* >", status: 2}}, []string{"rm -f -- '/etc/x/ifcfg-eth1'", "nmcli c reload"}},
		"suse":     {SUSE, []rule{written, {when: "is-active", status: 3}}, []string{"rm -f -- '/etc/x/ifcfg-eth1'"}},
		"netctl": {Arch, []rule{{when: "grep -l", stdout: "/etc/netctl/eth1\n"}, {when: "is-active", status: 3}},
			[]string{"netctl disable 'eth1' || true", "rm -f -- '/etc/netctl/eth1'"}},
	} {
		c := machine(t, test.rules...)
		if err := configure(t, test.guest, c, nil); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		c.absent("/sys/class/net")
		for _, text := range test.want {
			c.find(text)
		}
	}
}

func TestNoWayToSetUpNetworks(t *testing.T) {
	list := rule{when: "/sys/class/net", stdout: listing}
	for name, test := range map[string]struct {
		guest string
		rules []rule
	}{
		"netplan without renderer": {Ubuntu, []rule{list, {when: "is-active", status: 3}, {when: "command -v nmcli", status: 1}}},
		"redhat without either":    {RedHat, []rule{list, {when: "is-active", status: 3}, {when: "ifcfg-*", status: 2}, {when: "test -d", status: 1}}},
		"arch without any":         {Arch, []rule{list, {when: "is-active", status: 3}, {when: "command -v netctl", status: 1}}},
	} {
		c := machine(t, test.rules...)
		if err := configure(t, test.guest, c, []core.GuestNetwork{dhcp}); !errors.Is(err, ErrNetworkUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
		if slices.ContainsFunc(c.asked, func(line string) bool { return strings.Contains(line, "printf") }) {
			t.Errorf("%s wrote something:\n%s", name, c.all())
		}
	}
}

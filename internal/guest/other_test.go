package guest

import (
	"errors"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
)

const testKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIN1YdxBpNlzxDqfJyw/QKow1F+wvG9hXGoqiysfJOn5Y"

// detected returns the guest of a name as the program uses it.
func detected(t *testing.T, name string) core.Guest {
	t.Helper()
	g, err := Detect(t.Context(), nil, name)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

const (
	bsdListing = `em0: flags=8843<UP> metric 0 mtu 1500
	ether 08:00:27:aa:aa:aa
	inet 10.0.2.15 netmask 0xffffff00 broadcast 10.0.2.255
em3: flags=8843<UP> metric 0 mtu 1500
	ether 08:00:27:00:00:01
em1: flags=8843<UP> metric 0 mtu 1500
	ether 08:00:27:00:00:02
em2: flags=8843<UP> metric 0 mtu 1500
	ether 08:00:27:00:00:03
lo0: flags=8049<UP> metric 0 mtu 16384
	inet 127.0.0.1 netmask 0xff000000
`
	darwinHardware = `
Hardware Port: Ethernet
Device: en0
Ethernet Address: 08:00:27:aa:aa:aa

Hardware Port: Ethernet Adapter (en1)
Device: en1
Ethernet Address: 08:00:27:00:00:01

Hardware Port: Ethernet 3
Device: en2
Ethernet Address: 08:00:27:00:00:02

Hardware Port: Ethernet 4
Device: en3
Ethernet Address: 08:00:27:00:00:03
`
	darwinOrder = `An asterisk (*) denotes that a network service is disabled.
(1) Ethernet
(Hardware Port: Ethernet, Device: en0)

(2) It's second
(Hardware Port: Ethernet Adapter (en1), Device: en1)

(*) Ethernet 3
(Hardware Port: Ethernet 3, Device: en2)

(3) Ethernet 4
(Hardware Port: Ethernet 4, Device: en3)
`
	esxiList = `Name    PCI Device    Driver  Admin Status  Link Status  Speed  Duplex  MAC Address         MTU
vmnic0  0000:02:00.0  e1000   Up            Up            1000  Full    08:00:27:aa:aa:aa  1500
vmnic1  0000:02:01.0  e1000   Up            Up            1000  Full    08:00:27:00:00:01  1500
vmnic2  0000:02:02.0  e1000   Up            Up            1000  Full    08:00:27:00:00:02  1500
`
	sunList = "net0:8\\:0\\:27\\:aa\\:aa\\:aa\nnet2:8\\:0\\:27\\:0\\:0\\:1\nnet1:8\\:0\\:27\\:0\\:0\\:2\n"
)

// The whole of what each system is asked to do, with what the system itself
// needs to say.
func TestConfigureOtherNetworks(t *testing.T) {
	linux := rule{when: "/sys/class/net", stdout: listing}
	noSystemd := rule{when: "/run/systemd", status: 1}
	notActive := rule{when: "is-active", status: 3}
	ifconfig := rule{when: "/sbin/ifconfig -a", stdout: bsdListing}
	old := "hostname=\"a\"\n#VAGRANT-BEGIN\nifconfig_em9=\"DHCP\"\n#VAGRANT-END\n"
	four := []core.GuestNetwork{dhcp, static}
	for name, test := range map[string]struct {
		guest string
		list  []core.GuestNetwork
		rules []rule
	}{
		"gentoo_openrc": {Gentoo, networks, []rule{linux, noSystemd}},
		"slackware":     {Slackware, four, []rule{linux}},
		"tinycore":      {TinyCore, four, []rule{linux}},
		"alt_etcnet":    {Alt, four, []rule{linux, notActive, {when: "grep -l", stdout: "/etc/net/ifaces/eth9/options\n"}}},
		"pld":           {PLD, networks, []rule{linux, {when: "nmcli -t general", status: 1}}},
		"photon":        {Photon, networks, []rule{linux}},
		"nixos":         {NixOS, networks, []rule{linux}},
		"freebsd":       {FreeBSD, networks, []rule{ifconfig, {when: "cat /etc/rc.conf", stdout: old}}},
		"openbsd": {OpenBSD, networks, []rule{
			{when: "/sbin/ifconfig -a", stdout: strings.ReplaceAll(bsdListing, "ether", "lladdr")},
			{when: "grep -l", stdout: "/etc/hostname.em9\n"},
		}},
		"netbsd": {NetBSD, four, []rule{
			{when: "/sbin/ifconfig -a", stdout: strings.ReplaceAll(bsdListing, "ether", "address:")},
		}},
		"darwin": {Darwin, networks, []rule{{when: "hardwareports", stdout: darwinHardware},
			{when: "serviceorder", stdout: darwinOrder}}},
		"solaris":   {Solaris, four, nil},
		"solaris11": {Solaris11, four, []rule{{when: "dladm", stdout: sunList}}},
		"esxi":      {ESXi, four, []rule{{when: "nic list", stdout: esxiList}}},
	} {
		t.Run(name, func(t *testing.T) {
			c := machine(t, test.rules...)
			err := detected(t, test.guest).(core.NetworkConfigurer).ConfigureNetworks(t.Context(), c, test.list)
			if err != nil {
				t.Fatal(err)
			}
			golden(t, "commands_"+name, c.all()+"\n")
		})
	}
}

// A system Vagrant has no IPv6 settings for refuses before it changes anything.
func TestNoIPv6(t *testing.T) {
	for _, name := range []string{NetBSD, Solaris, Solaris11, OmniOS, SmartOS, ESXi, Slackware, TinyCore} {
		c := machine(t, rule{when: "/sys/class/net", stdout: listing})
		err := detected(t, name).(core.NetworkConfigurer).ConfigureNetworks(t.Context(), c, []core.GuestNetwork{static6})
		if !errors.Is(err, ErrNetwork) {
			t.Errorf("%s: %v", name, err)
		}
		c.absent("sudo:", "localcli")
	}
}

func TestNixOS(t *testing.T) {
	set := detected(t, NixOS).(core.HostnameSetter)
	c := machine(t)
	if err := set.SetHostname(t.Context(), c, "web.example.test"); err != nil {
		t.Fatal(err)
	}
	line := c.find("nixos-rebuild switch")
	for _, part := range []string{`networking.hostName = "web";`, `networking.domain = "example.test";`, "'/etc/nixos/vagrant-hostname.nix'"} {
		if !strings.Contains(line, part) {
			t.Errorf("no %s in:\n%s", part, line)
		}
	}
	c.absent("/etc/hosts")

	c = machine(t, rule{when: "grep -qsF", status: 1})
	if err := set.SetHostname(t.Context(), c, "web"); !errors.Is(err, ErrNixImport) {
		t.Error(err)
	}
	c.absent("printf", "nixos-rebuild")

	built := "# Generated by vgo. Do not modify.\n{ ... }:\n{\n  networking.hostName = \"web\";\n}\n# Applied\n"
	c = machine(t, rule{when: "cat /etc/nixos", stdout: built})
	if err := set.SetHostname(t.Context(), c, "web"); err != nil {
		t.Error(err)
	}
	c.absent("nixos-rebuild")
}

func TestWithHostname(t *testing.T) {
	for before, want := range map[string]string{
		"":                         "hostname=\"b.c\"\n",
		"a=1\nhostname=old\nb=2\n": "a=1\nhostname=\"b.c\"\nb=2\n",
		"hostname=\"x\"\n#hostname=y\nhostname=z": "hostname=\"b.c\"\n#hostname=y\n",
	} {
		if got := withHostname(before, "b.c"); got != want {
			t.Errorf("%q: %q, want %q", before, got, want)
		}
	}
}

func TestOtherHostnames(t *testing.T) {
	for name, parts := range map[string][]string{
		FreeBSD:   {"/etc/rc.conf", `hostname="web.test"`, "127.0.0.1\tweb.test web"},
		OpenBSD:   {"/etc/myname", "127.0.0.1\tweb.test web"},
		Darwin:    {"scutil --set LocalHostName 'web'\n", "scutil --set HostName 'web.test'"},
		Solaris:   {"uname -S 'web.test'"},
		Solaris11: {"setprop config/nodename = astring: 'web.test'"},
		SmartOS:   {"pfexec sh -c ", "/usbkey/config"},
		OpenWrt:   {"uci set 'system.@system[0].hostname'='web.test'"},
		Haiku:     {"hostname 'web'"},
		ESXi:      {"localcli system hostname set -H 'web.test'"},
	} {
		g := detected(t, name).(core.HostnameSetter)
		c := machine(t)
		if name != FreeBSD && name != OpenBSD { // they ask in the script that sets it
			c = machine(t, rule{when: "test \"$(", status: 1, times: 1})
		}
		if err := g.SetHostname(t.Context(), c, "web.test"); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, part := range parts {
			c.find(part)
		}
		c = machine(t)
		if err := g.SetHostname(t.Context(), c, "$(reboot)"); !errors.Is(err, ErrHostname) {
			t.Errorf("%s: %v", name, err)
		}
		c.expect()
	}
}

func TestOtherHalts(t *testing.T) {
	for name, want := range map[string]string{
		BSD: "sudo: /sbin/shutdown -p now", OpenBSD: "sudo: /sbin/shutdown -p -h now",
		Darwin: "sudo: /sbin/shutdown -h now", Solaris: "/usr/sbin/shutdown -y -i5 -g0",
		SmartOS: "pfexec sh -c '/usr/sbin/poweroff'", OpenWrt: "poweroff", Haiku: "/bin/shutdown",
		ESXi: "/bin/halt -d 0", TinyCore: "sudo: poweroff",
	} {
		c := machine(t)
		if err := detected(t, name).Halt(t.Context(), c); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got := c.find(want); !strings.HasSuffix(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
		if name == OpenWrt || name == Haiku || name == ESXi || name == SmartOS {
			c.absent("sudo:")
		}
	}
}

func TestKeyDirectories(t *testing.T) {
	for name, want := range map[string]string{
		FreeBSD: "d=~/.ssh\n", Solaris: "d=~/.ssh\n", OpenWrt: "d=/etc/dropbear\n",
		Haiku: "B_USER_SETTINGS_DIRECTORY", ESXi: "/etc/ssh/keys-$USER", SmartOS: "d=/usbkey/config.inc\n",
	} {
		c, g := machine(t), detected(t, name)
		if err := errors.Join(g.InsertPublicKey(t.Context(), c, testKey), g.RemovePublicKey(t.Context(), c, testKey)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if strings.Count(c.all(), want) < 2 {
			t.Errorf("%s: not twice %q in:\n%s", name, want, c.all())
		}
		c.absent("sudo:")
	}
}

func TestFreeBSDMount(t *testing.T) {
	mounter := detected(t, FreeBSD).(core.SharedFolderMounter)
	mount := core.SharedMount{Name: "a_share", GuestPath: "/a dir", Owner: "1001", Group: "1001"}
	c := machine(t, rule{when: "mount -p", stdout: "/a dir\n/dev/ada0p2\t\t/\t\tufs\trw\t1 1\n"})
	if err := mounter.MountSharedFolder(t.Context(), c, mount); err != nil {
		t.Fatal(err)
	}
	c.find("sudo: mount -t vboxvfs -o 'uid=1001,gid=1001' 'a_share' '/a dir'")
	c.find("sudo: chown 1001:1001 '/a dir'")

	// It is there already.
	c = machine(t, rule{when: "mount -p", stdout: "/a dir\na_share\t\t/a dir\t\tvboxvfs\trw\t0 0\n"})
	if err := mounter.MountSharedFolder(t.Context(), c, mount); err != nil {
		t.Fatal(err)
	}
	c.absent("vboxvfs", "chown")
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"context"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/core"
)

// Systems without sudo, where one logs in as the superuser.

// openwrt is OpenWrt. Vagrant sets up no networks there.
type openwrt struct{}

// haiku is Haiku.
type haiku struct{}

// esxi is the hypervisor of VMware.
type esxi struct{}

var (
	_ core.Guest             = openwrt{}
	_ core.HostnameSetter    = openwrt{}
	_ core.RsyncPreparer     = openwrt{}
	_ core.RsyncRemote       = openwrt{}
	_ core.Guest             = haiku{}
	_ core.HostnameSetter    = haiku{}
	_ core.RsyncPreparer     = haiku{}
	_ core.RsyncRemote       = haiku{}
	_ core.Guest             = esxi{}
	_ core.HostnameSetter    = esxi{}
	_ core.NetworkConfigurer = esxi{}
)

// plainRsync is the rsync of a guest where files stay the login user's.
const plainRsync = "rsync -zz"

// Name returns OpenWrt.
func (openwrt) Name() string { return OpenWrt }

// Halt asks the system to shut down. OpenWrt has no command that also turns the
// power off on every device; poweroff does where it can be done.
func (openwrt) Halt(ctx context.Context, c core.Communicator) error {
	return shutDown(ctx, asLogin(c), "poweroff")
}

// dropbearKeys is the directory of the keys of OpenWrt's SSH server.
const dropbearKeys = "/etc/dropbear"

// InsertPublicKey adds the key to those of dropbear, once.
func (openwrt) InsertPublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	return insertKey(ctx, c, dropbearKeys, publicKey)
}

// RemovePublicKey undoes InsertPublicKey.
func (openwrt) RemovePublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	return removeKey(ctx, c, dropbearKeys, publicKey)
}

// SetHostname names the system by the whole name.
func (openwrt) SetHostname(ctx context.Context, c core.Communicator, hostname string) error {
	if _, err := checkHostname(hostname); err != nil {
		return err
	}
	q := quote(hostname)
	set, err := succeeds(ctx, c, "test \"$(uci get 'system.@system[0].hostname')\" = "+q, false)
	if err != nil || set {
		return err
	}
	return run(ctx, c, "set the hostname", core.GuestCommand{Line: strict([]string{
		"uci set 'system.@system[0].hostname'=" + q,
		"uci commit system",
		"/etc/init.d/system reload",
	})})
}

// PrepareRsync installs rsync if it is missing and creates guestPath.
func (openwrt) PrepareRsync(ctx context.Context, c core.Communicator, guestPath string) error {
	// Newer releases have apk in place of opkg.
	install := "if command -v opkg >/dev/null; then opkg update && opkg install rsync; else apk add --update-cache rsync; fi"
	return prepareRsync(ctx, asLogin(c), OpenWrt, core.GuestCommand{Line: install}, guestPath)
}

// RsyncCommand is rsync without sudo.
func (openwrt) RsyncCommand() string { return plainRsync }

// RsyncOwner is nil: the files stay the login user's.
func (openwrt) RsyncOwner(core.Communicator) core.Communicator { return nil }

// Name returns Haiku.
func (haiku) Name() string { return Haiku }

// Halt asks the system to shut down.
func (haiku) Halt(ctx context.Context, c core.Communicator) error {
	return shutDown(ctx, asLogin(c), "/bin/shutdown")
}

const haikuKeys = "$(finddir B_USER_SETTINGS_DIRECTORY)/ssh"

// InsertPublicKey adds the key to those of the login user, once.
func (haiku) InsertPublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	return insertKey(ctx, c, haikuKeys, publicKey)
}

// RemovePublicKey undoes InsertPublicKey.
func (haiku) RemovePublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	return removeKey(ctx, c, haikuKeys, publicKey)
}

// SetHostname names the system by the first label and adds the name to its file
// of hosts.
func (haiku) SetHostname(ctx context.Context, c core.Communicator, hostname string) error {
	short, err := checkHostname(hostname)
	if err != nil {
		return err
	}
	const what = "read the file of hosts"
	const file = `"$(finddir B_SYSTEM_SETTINGS_DIRECTORY)/network/hosts"`
	hosts, err := output(ctx, c, what, core.GuestCommand{Line: "test ! -e " + file + " || cat " + file})
	if err != nil {
		return err
	}
	changed, _ := addHost(hosts, hostname, short, loopback)
	q := quote(short)
	lines := []string{`d="$(finddir B_SYSTEM_SETTINGS_DIRECTORY)/network"`, `mkdir -p "$d"`}
	if changed != hosts {
		lines = append(lines, "printf '%s' "+quote(changed)+` > "$d/hosts"`)
	}
	lines = append(lines, "echo "+q+` > "$d/hostname"`, "hostname "+q)
	return run(ctx, c, "set the hostname", core.GuestCommand{Line: strict(lines)})
}

// PrepareRsync installs rsync if it is missing and creates guestPath.
func (haiku) PrepareRsync(ctx context.Context, c core.Communicator, guestPath string) error {
	return prepareRsync(ctx, asLogin(c), Haiku, core.GuestCommand{Line: "pkgman install -y rsync"}, guestPath)
}

// RsyncCommand is rsync without sudo.
func (haiku) RsyncCommand() string { return plainRsync }

// RsyncOwner is nil: the files stay the login user's.
func (haiku) RsyncOwner(core.Communicator) core.Communicator { return nil }

// Name returns ESXi.
func (esxi) Name() string { return ESXi }

// Halt asks the system to shut down.
func (esxi) Halt(ctx context.Context, c core.Communicator) error {
	return shutDown(ctx, asLogin(c), "/bin/halt -d 0")
}

// esxiKeys is the directory that the SSH server of ESXi is set up with.
const esxiKeys = `$(if grep -q '^AuthorizedKeysFile[[:space:]]*/etc/ssh/keys-%u/authorized_keys' /etc/ssh/sshd_config; ` +
	`then echo "/etc/ssh/keys-$USER"; else echo ~/.ssh; fi)`

// InsertPublicKey adds the key to those of the login user, once.
func (esxi) InsertPublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	return insertKey(ctx, c, esxiKeys, publicKey)
}

// RemovePublicKey undoes InsertPublicKey.
func (esxi) RemovePublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	return removeKey(ctx, c, esxiKeys, publicKey)
}

// SetHostname names the system by the whole name.
func (esxi) SetHostname(ctx context.Context, c core.Communicator, hostname string) error {
	if _, err := checkHostname(hostname); err != nil {
		return err
	}
	return run(ctx, c, "set the hostname",
		core.GuestCommand{Line: "localcli system hostname set -H " + quote(hostname)})
}

// ConfigureNetworks gives each adapter a switch and a port of its own, numbered
// like the adapter.
func (esxi) ConfigureNetworks(ctx context.Context, c core.Communicator, networks []core.GuestNetwork) error {
	links, err := checkNetworks(networks)
	if err != nil || len(links) == 0 {
		return err
	}
	if err = onlyIPv4(ESXi, links); err != nil {
		return err
	}
	list, err := output(ctx, c, "list the network interfaces",
		core.GuestCommand{Line: "localcli network nic list"})
	if err != nil {
		return err
	}
	addresses := map[string]string{}
	for line := range strings.Lines(list) {
		fields := strings.Fields(line)
		for _, field := range fields {
			if strings.Count(field, ":") == 5 {
				addresses[fields[0]] = normalMAC(field)
			}
		}
	}
	if err = nameDevices(links, addresses, bsdDevice); err != nil {
		return err
	}
	const network = "localcli network "
	var lines []string
	for _, l := range links {
		n := strconv.Itoa(l.Adapter)
		port, group, vswitch := "vmk"+n, "VagrantNetwork"+n, "vSwitch"+n
		address := network + "ip interface ipv4 set -i " + port
		if l.DHCP {
			address += " -t dhcp"
		} else {
			address += " -t static --ipv4 " + l.Address + " --netmask " + l.Netmask
		}
		lines = append(lines,
			"if "+network+"ip interface ipv4 get -i "+port+" >/dev/null 2>&1; then "+network+"ip interface remove -i "+port+"; fi",
			"if "+network+"vswitch standard list -v "+vswitch+" >/dev/null 2>&1; then "+network+"vswitch standard remove -v "+vswitch+"; fi",
			network+"vswitch standard add -v "+vswitch,
			network+"vswitch standard uplink add -v "+vswitch+" -u "+l.Device,
			network+"vswitch standard portgroup add -v "+vswitch+" -p "+group,
			network+"ip interface add -i "+port+" -p "+group,
			address)
	}
	return run(ctx, c, "set up networks", core.GuestCommand{Line: strict(lines)})
}

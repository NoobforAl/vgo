// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/core"
)

// sun is Solaris, or a system made from illumos.
type sun struct{ name string }

// smartOS becomes the superuser with pfexec, and has its settings on a USB key
// when it is the system that runs the others.
type smartOS struct{ sun }

var (
	_ core.Guest               = sun{}
	_ core.HostnameSetter      = sun{}
	_ core.NetworkConfigurer   = sun{}
	_ core.SharedFolderMounter = sun{}
	_ core.RsyncPreparer       = sun{}
	_ core.RsyncRemote         = smartOS{}
)

func newSun(name string) core.Guest {
	if name == SmartOS {
		return smartOS{sun{name: name}}
	}
	return sun{name: name}
}

// posix puts the programs that do what POSIX says before those of old Solaris.
func (g sun) posix(c core.Communicator) core.Communicator {
	a := adapted{Communicator: c, before: "PATH=/usr/xpg4/bin:$PATH:/usr/sbin:/sbin; export PATH\n"}
	if g.name == SmartOS {
		a.superuser = func(line string) string { return "pfexec sh -c " + quote(line) }
	}
	return a
}

// Name returns one of the names of catalog.go.
func (g sun) Name() string { return g.name }

// InsertPublicKey is that of loginKeys, with the grep of POSIX.
func (g sun) InsertPublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	return insertKey(ctx, g.posix(c), homeKeys, publicKey)
}

// RemovePublicKey is that of loginKeys, with the grep of POSIX.
func (g sun) RemovePublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	return removeKey(ctx, g.posix(c), homeKeys, publicKey)
}

// Halt asks the system to shut down and to turn the power off.
func (g sun) Halt(ctx context.Context, c core.Communicator) error {
	if g.name == SmartOS {
		return shutDown(ctx, g.posix(c), "/usr/sbin/poweroff")
	}
	return shutDown(ctx, g.posix(c), "/usr/sbin/shutdown -y -i5 -g0")
}

// SetHostname names the system by the whole name.
func (g sun) SetHostname(ctx context.Context, c core.Communicator, hostname string) error {
	if _, err := checkHostname(hostname); err != nil {
		return err
	}
	c = g.posix(c)
	q := quote(hostname)
	set, err := succeeds(ctx, c, `test "$(uname -n)" = `+q, false)
	if err != nil || set {
		return err
	}
	nodename := "echo " + q + " > /etc/nodename\n"
	var line string
	switch g.name {
	case Solaris:
		line = nodename + "uname -S " + q
	case Solaris11:
		// Solaris keeps the name in the service; illumos, which looks the same
		// from outside, still reads /etc/nodename.
		line = `if svccfg -s system/identity:node listprop config/nodename 2>/dev/null | grep nodename >/dev/null; then
  svccfg -s system/identity:node setprop config/nodename = astring: ` + q + `
  svccfg -s system/identity:node setprop config/loopback = astring: ` + q + `
  svccfg -s system/identity:node refresh
  svcadm restart system/identity:node
else
` + nodename + "hostname " + q + `
fi`
	case SmartOS:
		line = `if test -f /usbkey/config && test "$(zonename)" = global; then
  sed 's/^hostname=.*/hostname=` + hostname + `/' /usbkey/config > /tmp/vgo-config
  cat /tmp/vgo-config > /usbkey/config
  rm -f /tmp/vgo-config
fi
` + nodename + "hostname " + q
	default:
		line = nodename + "hostname " + q
	}
	return run(ctx, c, "set the hostname", core.GuestCommand{Line: strict([]string{line}), Sudo: true})
}

// PrepareRsync creates guestPath for the login user. Only OmniOS has a known way
// to install rsync, as in Vagrant.
func (g sun) PrepareRsync(ctx context.Context, c core.Communicator, guestPath string) error {
	var install core.GuestCommand
	if g.name == OmniOS {
		install = core.GuestCommand{Line: "pkg install rsync", Sudo: true}
	}
	return prepareRsync(ctx, g.posix(c), g.name, install, guestPath)
}

// MountSharedFolder mounts a VirtualBox shared folder, with the guest additions
// of the box.
func (g sun) MountSharedFolder(ctx context.Context, c core.Communicator, m core.SharedMount) error {
	c = g.posix(c)
	checked, err := checkMount(ctx, c, m)
	if err != nil {
		return err
	}
	q := quote(checked.directory)
	table, err := output(ctx, c, "create the directory of a shared folder",
		core.GuestCommand{Line: "mkdir -p " + q + " && cat /etc/mnttab", Sudo: true})
	if err != nil {
		return err
	}
	const vboxfs = "vboxfs"
	source, filesystem, mounted := mountedOn(table, checked.directory)
	if mounted && filesystem == vboxfs {
		if source == m.Name {
			return nil
		}
		// Another share. If it is busy, the new one fails to mount.
		if _, err = succeeds(ctx, c, "umount "+q, true); err != nil {
			return err
		}
	}
	options := append([]string{"uid=" + checked.uid, "gid=" + checked.gid}, checked.options...)
	line := "/sbin/mount -F " + vboxfs + " -o " + quote(strings.Join(options, ",")) + " " + quote(m.Name) + " " + q
	var said strings.Builder
	status, err := c.Execute(ctx, core.GuestCommand{Line: line, Sudo: true, Stderr: &said})
	if err != nil {
		return err
	}
	if status != 0 {
		return ErrMount.With("command", line).With("output", strings.TrimSpace(said.String()))
	}
	if checked.readOnly {
		return nil
	}
	return run(ctx, c, "finish mounting a shared folder",
		core.GuestCommand{Line: "chown " + checked.uid + ":" + checked.gid + " " + q, Sudo: true})
}

// sunDevice is what Solaris calls a network card.
var sunDevice = regexp.MustCompile(`^[a-z][a-z0-9_]{0,29}[0-9]$`)

// ConfigureNetworks brings the interfaces up. Solaris 11 and OmniOS keep them
// with ipadm, the others in /etc/hostname.DEVICE.
func (g sun) ConfigureNetworks(ctx context.Context, c core.Communicator, networks []core.GuestNetwork) error {
	links, err := checkNetworks(networks)
	if err != nil || len(links) == 0 {
		return err
	}
	if err = onlyIPv4(g.name, links); err != nil {
		return err
	}
	c = g.posix(c)
	if err = g.findDevices(ctx, c, links); err != nil {
		return err
	}
	var lines []string
	for _, l := range links {
		if g.name == Solaris11 || g.name == OmniOS {
			lines = append(lines, ipadm(l)...)
		} else {
			lines = append(lines, plumb(l)...)
		}
	}
	return run(ctx, c, "set up networks", core.GuestCommand{Line: strict(lines), Sudo: true})
}

// findDevices gives each link the name of the interface with its address.
// Solaris 10 does not tell the address of a card that is not in use; there the
// name is counted from the adapter, as Vagrant does everywhere.
func (g sun) findDevices(ctx context.Context, c core.Communicator, links []link) error {
	if g.name == Solaris {
		for i := range links {
			links[i].Device = "e1000g" + strconv.Itoa(links[i].Adapter)
		}
		return nil
	}
	out, err := output(ctx, c, "list the network interfaces",
		core.GuestCommand{Line: "dladm show-phys -m -p -o link,address", Sudo: true})
	if err != nil {
		return err
	}
	addresses := map[string]string{}
	for line := range strings.Lines(out) {
		// net1:8\:0\:27\:a\:b\:c
		device, address, _ := strings.Cut(strings.TrimSpace(line), ":")
		addresses[device] = normalMAC(strings.ReplaceAll(address, `\`, ""))
	}
	return nameDevices(links, addresses, sunDevice)
}

func ipadm(l link) []string {
	address := l.Device + "/v4"
	lines := []string{
		// illumos knows only the second word.
		"ipadm show-if " + l.Device + " >/dev/null 2>&1 || ipadm create-ip " + l.Device +
			" 2>/dev/null || ipadm create-if " + l.Device,
		"if ipadm show-addr " + address + " >/dev/null 2>&1; then ipadm delete-addr " + address + "; fi",
	}
	if l.DHCP {
		return append(lines, "ipadm create-addr -T dhcp "+address)
	}
	return append(lines, "ipadm create-addr -T static -a "+l.Address+"/"+strconv.Itoa(l.Prefix)+" "+address)
}

func plumb(l link) []string {
	ifconfig := "/sbin/ifconfig " + l.Device
	lines := []string{ifconfig + " plumb"}
	if l.DHCP {
		return append(lines, ifconfig+" dhcp start",
			": > /etc/hostname."+l.Device, ": > /etc/dhcp."+l.Device)
	}
	return append(lines,
		ifconfig+" inet "+l.Address+" netmask "+l.Netmask,
		ifconfig+" up",
		"rm -f /etc/dhcp."+l.Device,
		"echo '"+l.Address+" netmask "+l.Netmask+"' > /etc/hostname."+l.Device)
}

// usbKeys is where the system that runs the others keeps its keys: its home
// directory is in memory.
const usbKeys = "/usbkey/config.inc"

func (g smartOS) keyDirectories(ctx context.Context, c core.Communicator) ([]string, error) {
	global, err := succeeds(ctx, c, "test -d "+usbKeys+` && test "$(zonename)" = global`, false)
	if err != nil {
		return nil, err
	}
	if global {
		return []string{usbKeys, homeKeys}, nil
	}
	return []string{homeKeys}, nil
}

// InsertPublicKey adds the key to the login user, and to the USB key if there is
// one.
func (g smartOS) InsertPublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	return g.keys(ctx, c, publicKey, insertKey)
}

// RemovePublicKey undoes InsertPublicKey.
func (g smartOS) RemovePublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	return g.keys(ctx, c, publicKey, removeKey)
}

func (g smartOS) keys(ctx context.Context, c core.Communicator, publicKey string,
	change func(context.Context, core.Communicator, string, string) error,
) error {
	c = g.posix(c)
	directories, err := g.keyDirectories(ctx, c)
	if err != nil {
		return err
	}
	for _, directory := range directories {
		if err := change(ctx, c, directory, publicKey); err != nil {
			return err
		}
	}
	return nil
}

// RsyncCommand runs rsync as the superuser.
func (g smartOS) RsyncCommand() string { return "pfexec rsync" }

// RsyncOwner runs with pfexec what changes the owner of the files.
func (g smartOS) RsyncOwner(c core.Communicator) core.Communicator { return g.posix(c) }

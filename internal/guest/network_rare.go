// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/core"
)

// The files of the networks of the rarer Linux systems.
const (
	gentooNet    = "/etc/conf.d/net"
	slackwareNet = "/etc/rc.d/rc.inet1.conf"
	altNet       = "/etc/net/ifaces"
)

// Variable is the device as a part of the name of a shell variable.
func (l link) Variable() string {
	return strings.Map(func(r rune) rune {
		if r == '.' || r == '-' {
			return '_'
		}
		return r
	}, l.Device)
}

// gentoo uses systemd-networkd with systemd, and netifrc with OpenRC.
func gentoo(ctx context.Context, c core.Communicator, links []link) error {
	ok, err := systemd(ctx, c)
	if err != nil {
		return err
	}
	if ok {
		return networkdNetworks(ctx, c, links)
	}
	content, err := readFile(ctx, c, gentooNet)
	if err != nil {
		return err
	}
	rest, found, err := withoutBlocks(gentooNet, content)
	if err != nil || len(links) == 0 && !found {
		return err
	}
	netifrc, err := succeeds(ctx, c, "test -e /etc/init.d/net.lo", true)
	if err != nil {
		return err
	}
	if !netifrc {
		return ErrNetworkUnsupported.With("reason", "it has neither systemd nor netifrc")
	}
	var down, up []string
	for _, l := range links {
		block, err := render("gentoo", l)
		if err != nil {
			return err
		}
		rest += block
		service := "net." + l.Device
		down = append(down,
			"ln -sf net.lo "+quote("/etc/init.d/"+service),
			quote("/etc/init.d/"+service)+" stop || true")
		up = append(up,
			quote("/etc/init.d/"+service)+" start",
			"rc-update add "+quote(service)+" default")
	}
	lines := slices.Concat(down, writeFile(gentooNet, rest, "0644"), up)
	return run(ctx, c, "set up networks with netifrc", core.GuestCommand{Line: strict(lines), Sudo: true})
}

// slackware keeps the interfaces in rc.inet1.conf, by the number of the adapter.
func slackware(ctx context.Context, c core.Communicator, links []link) error {
	if err := onlyIPv4(Slackware, links); err != nil {
		return err
	}
	content, err := readFile(ctx, c, slackwareNet)
	if err != nil {
		return err
	}
	rest, found, err := withoutBlocks(slackwareNet, content)
	if err != nil || len(links) == 0 && !found {
		return err
	}
	var up []string
	for _, l := range links {
		block, err := render("slackware", l)
		if err != nil {
			return err
		}
		rest += block
		up = append(up, "sh /etc/rc.d/rc.inet1 "+quote(l.Device+"_restart"))
		up = append(up, hasAddress(l)...)
	}
	lines := append(writeFile(slackwareNet, rest, "0644"), up...)
	return run(ctx, c, "set up networks", core.GuestCommand{Line: strict(lines), Sudo: true})
}

// tinyCore sets the interfaces up until the next start, which is when vgo does
// it again: the system keeps no files.
func tinyCore(ctx context.Context, c core.Communicator, links []link) error {
	if err := onlyIPv4(TinyCore, links); err != nil {
		return err
	}
	if len(links) == 0 {
		return nil
	}
	var lines []string
	for _, l := range links {
		q, pid := quote(l.Device), quote("/var/run/udhcpc."+l.Device+".pid")
		lines = append(lines, "test ! -s "+pid+` || kill "$(cat `+pid+`)" || true`)
		if l.DHCP {
			lines = append(lines, "/sbin/udhcpc -b -i "+q+" -p "+pid)
			continue
		}
		lines = append(lines, "/sbin/ifconfig "+q+" "+l.Address+" netmask "+l.Netmask+" up")
	}
	return run(ctx, c, "set up networks", core.GuestCommand{Line: strict(lines), Sudo: true})
}

// alt uses what runs: NetworkManager, systemd-networkd or else etcnet.
func alt(ctx context.Context, c core.Communicator, links []link) error {
	manager, err := active(ctx, c, "NetworkManager")
	if err != nil {
		return err
	}
	if manager {
		return networkManager(ctx, c, links)
	}
	networkd, err := active(ctx, c, "systemd-networkd")
	if err != nil {
		return err
	}
	if networkd {
		return networkdNetworks(ctx, c, links)
	}
	if err = onlyIPv4(Alt, links); err != nil {
		return err
	}
	stale, err := vgoFiles(ctx, c, beginMark, altNet+"/*/options "+altNet+"/*/ipv4address")
	if err != nil || len(links) == 0 && len(stale) == 0 {
		return err
	}
	var lines, up []string
	for _, l := range links {
		lines = append(lines, "/sbin/ifdown "+quote(l.Device)+" || true")
	}
	for _, file := range stale {
		lines = append(lines, "rm -f -- "+quote(file))
	}
	for _, l := range links {
		options, err := render("alt", l)
		if err != nil {
			return err
		}
		directory := altNet + "/" + l.Device
		lines = append(lines, "mkdir -p "+quote(directory),
			"rm -f "+quote(directory+"/ipv4address")+" "+quote(directory+"/ipv4route"))
		lines = append(lines, writeFile(directory+"/options", options, "0644")...)
		if !l.DHCP {
			address := beginMark + "\n" + l.Address + "/" + strconv.Itoa(l.Prefix) + "\n" + endMark + "\n"
			lines = append(lines, writeFile(directory+"/ipv4address", address, "0644")...)
		}
		up = append(up, "/sbin/ifup "+quote(l.Device))
	}
	return run(ctx, c, "set up networks with etcnet",
		core.GuestCommand{Line: strict(append(lines, up...)), Sudo: true})
}

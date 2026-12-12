// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"context"
	"strings"

	"github.com/NoobforAl/vgo/internal/core"
)

// The files of ifupdown, netplan and systemd-networkd.
const (
	interfacesFile = "/etc/network/interfaces"
	netplanFile    = "/etc/netplan/50-vagrant.yaml"
	networkdFiles  = "/etc/systemd/network/*-vagrant-*.network"

	beginMark = "#VAGRANT-BEGIN"
	endMark   = "#VAGRANT-END"
)

// debian sets up networks with what the system uses: netplan, systemd-networkd
// or ifupdown.
func (g guest) debian(ctx context.Context, c core.Communicator, links []link) error {
	ok, err := systemd(ctx, c)
	if err != nil {
		return err
	}
	if ok {
		netplan, err := succeeds(ctx, c, "command -v netplan >/dev/null", true)
		if err != nil {
			return err
		}
		if netplan {
			return netplanNetworks(ctx, c, links)
		}
		networkd, err := active(ctx, c, "systemd-networkd")
		if err != nil {
			return err
		}
		if networkd {
			return networkdNetworks(ctx, c, links)
		}
	}
	return g.ifupdown(ctx, c, links)
}

// withoutBlocks takes the blocks of an earlier run out of /etc/network/interfaces.
func withoutBlocks(content string) (rest string, found bool, err error) {
	var kept []string
	inside := false
	for line := range strings.Lines(content) {
		line = strings.TrimSuffix(line, "\n")
		switch {
		case line == beginMark:
			inside, found = true, true
		case inside:
			inside = line != endMark
		default:
			kept = append(kept, line)
		}
	}
	if inside {
		return "", false, ErrNetworkUnsupported.With("reason",
			interfacesFile+" has a "+beginMark+" line without "+endMark+"; correct the file in the machine")
	}
	rest = strings.TrimRight(strings.Join(kept, "\n"), "\n")
	if rest != "" {
		rest += "\n"
	}
	return rest, found, nil
}

// ifupdown keeps the interfaces in /etc/network/interfaces, as Alpine and
// Debian do.
func (g guest) ifupdown(ctx context.Context, c core.Communicator, links []link) error {
	content, err := output(ctx, c, "read "+interfacesFile, core.GuestCommand{
		Line: "test ! -e " + interfacesFile + " || cat " + interfacesFile, Sudo: true})
	if err != nil {
		return err
	}
	rest, found, err := withoutBlocks(content)
	if err != nil {
		return err
	}
	if len(links) == 0 && !found {
		return nil
	}

	var lines []string
	// Down with the old settings, before the file changes. Only these
	// interfaces are touched, never the one vgo is connected through.
	for _, l := range links {
		lines = append(lines,
			"ifdown "+quote(l.Device)+" >/dev/null 2>&1 || true",
			"ip addr flush dev "+quote(l.Device))
	}
	for _, l := range links {
		block, err := render("ifupdown_"+l.kind(), l)
		if err != nil {
			return err
		}
		rest += block
	}
	lines = append(lines, writeFile(interfacesFile, rest, "0644")...)
	if err := run(ctx, c, "write "+interfacesFile, core.GuestCommand{Line: strict(lines), Sudo: true}); err != nil {
		return err
	}
	for _, l := range links {
		if err := g.ifup(ctx, c, l.Device); err != nil {
			return err
		}
	}
	return nil
}

// ifup brings an interface up, and tries a second time if it must.
func (g guest) ifup(ctx context.Context, c core.Communicator, device string) error {
	up := core.GuestCommand{Line: "ifup " + quote(device), Sudo: true}
	if run(ctx, c, "bring up "+device, up) == nil {
		return nil
	}
	if err := pause(ctx, g.retryDelay); err != nil {
		return err
	}
	return run(ctx, c, "bring up "+device, up)
}

func netplanNetworks(ctx context.Context, c core.Communicator, links []link) error {
	if len(links) == 0 {
		return run(ctx, c, "remove network settings", core.GuestCommand{
			Line: "test ! -e " + netplanFile + " || { rm -f " + netplanFile + " && netplan apply; }", Sudo: true})
	}
	// netplan can drive either of the two; the one that looks after the
	// interfaces is the one to use.
	networkd, err := active(ctx, c, "systemd-networkd")
	if err != nil {
		return err
	}
	renderer := "networkd"
	if networkd {
		for _, l := range links {
			managed, askErr := managedByNetworkManager(ctx, c, l.Device)
			if askErr != nil {
				return askErr
			}
			if managed {
				renderer = "NetworkManager"
				break
			}
		}
	} else {
		nmcli, askErr := succeeds(ctx, c, "command -v nmcli >/dev/null", true)
		if askErr != nil {
			return askErr
		}
		if !nmcli {
			return ErrNetworkUnsupported.With("reason", "No renderers compatible with netplan are "+
				"available on guest. Please install a compatible renderer.")
		}
		renderer = "NetworkManager"
	}
	content, err := render("netplan", struct {
		Renderer string
		Links    []link
	}{renderer, links})
	if err != nil {
		return err
	}
	lines := append(writeFile(netplanFile, content, "0600"), "netplan apply")
	return run(ctx, c, "set up networks with netplan", core.GuestCommand{Line: strict(lines), Sudo: true})
}

func networkdNetworks(ctx context.Context, c core.Communicator, links []link) error {
	if len(links) == 0 {
		found, err := succeeds(ctx, c, "ls "+networkdFiles+" >/dev/null 2>&1", true)
		if err != nil || !found {
			return err
		}
	}
	lines := []string{"mkdir -p /etc/systemd/network", "rm -f " + networkdFiles}
	var devices strings.Builder
	for _, l := range links {
		content, err := render("networkd", l)
		if err != nil {
			return err
		}
		// Low, so that no file of the box matches the interface first.
		lines = append(lines, writeFile("/etc/systemd/network/10-vagrant-"+l.Device+".network", content, "0644")...)
		devices.WriteString(" " + quote(l.Device))
	}
	// Only these interfaces; a restart, which touches all of them, is for a
	// systemd too old for that.
	apply := "networkctl reload"
	if devices.String() != "" {
		apply += " && networkctl reconfigure" + devices.String()
	}
	lines = append(lines, apply+" || systemctl restart systemd-networkd.service")
	return run(ctx, c, "set up networks with systemd-networkd", core.GuestCommand{Line: strict(lines), Sudo: true})
}

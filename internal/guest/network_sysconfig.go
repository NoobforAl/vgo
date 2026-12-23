// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"context"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/core"
)

// The directories of the settings of interfaces.
const (
	redhatScripts = "/etc/sysconfig/network-scripts"
	suseScripts   = "/etc/sysconfig/network"
	pldScripts    = "/etc/sysconfig/interfaces"
	connections   = "/etc/NetworkManager/system-connections"

	connectionMark = "org.freedesktop.NetworkManager.origin=vagrant"
)

// redhat writes ifcfg files where the system keeps them and NetworkManager
// connections where it does not: a newer system may still have the directory of
// the scripts, and ignore what is written there.
func redhat(ctx context.Context, c core.Communicator, links []link) error {
	manager, err := active(ctx, c, "NetworkManager")
	if err != nil {
		return err
	}
	scripts, err := succeeds(ctx, c, "ls "+redhatScripts+"/ifcfg-* >/dev/null 2>&1", true)
	if err != nil {
		return err
	}
	if manager && !scripts {
		return networkManager(ctx, c, links)
	}
	directory, err := succeeds(ctx, c, "test -d "+redhatScripts, true)
	if err != nil {
		return err
	}
	switch {
	case directory:
		return ifcfgNetworks(ctx, c, redhatScripts, links)
	case manager:
		return networkManager(ctx, c, links)
	}
	return ErrNetworkUnsupported.With("reason", "it has neither "+redhatScripts+" nor a running NetworkManager")
}

// ifcfgLines writes the ifcfg file of every link and removes those of an earlier
// run.
func ifcfgLines(directory, system string, stale []string, links []link) ([]string, error) {
	var lines []string
	for _, file := range stale {
		lines = append(lines, "rm -f -- "+quote(file))
	}
	for _, l := range links {
		content, err := render("ifcfg_"+system+"_"+l.kind(), l)
		if err != nil {
			return nil, err
		}
		lines = append(lines, writeFile(directory+"/ifcfg-"+l.Device, content, "0644")...)
	}
	return lines, nil
}

// ifcfgNetworks writes the ifcfg files of the Red Hat family into a directory.
func ifcfgNetworks(ctx context.Context, c core.Communicator, directory string, links []link) error {
	stale, err := vgoFiles(ctx, c, beginMark, directory+"/ifcfg-*")
	if err != nil {
		return err
	}
	if len(links) == 0 && len(stale) == 0 {
		return nil
	}
	running, err := succeeds(ctx, c, "nmcli -t general status >/dev/null 2>&1", true)
	if err != nil {
		return err
	}
	var down, up []string
	for i, l := range links {
		if running {
			if links[i].Managed, err = managedByNetworkManager(ctx, c, l.Device); err != nil {
				return err
			}
		}
		q := quote(l.Device)
		if links[i].Managed {
			down = append(down, "nmcli d disconnect "+q+" || true")
			up = append(up, "nmcli d connect "+q)
		} else {
			down = append(down, "/sbin/ifdown "+q+" || true")
			up = append(up, "/sbin/ifup "+q)
		}
	}
	files, err := ifcfgLines(directory, "redhat", stale, links)
	if err != nil {
		return err
	}
	lines := slices.Concat(down, files)
	if running {
		// Vagrant restarts NetworkManager; reading the files again leaves the
		// other connections alone.
		lines = append(lines, "nmcli c reload")
	}
	lines = append(lines, up...)
	return run(ctx, c, "set up networks", core.GuestCommand{Line: strict(lines), Sudo: true})
}

// suse uses NetworkManager where it runs, and the ifcfg files of wicked
// elsewhere.
func suse(ctx context.Context, c core.Communicator, links []link) error {
	manager, err := active(ctx, c, "NetworkManager")
	if err != nil {
		return err
	}
	if manager {
		return networkManager(ctx, c, links)
	}
	stale, err := vgoFiles(ctx, c, beginMark, suseScripts+"/ifcfg-*")
	if err != nil {
		return err
	}
	if len(links) == 0 && len(stale) == 0 {
		return nil
	}
	var lines []string
	for _, l := range links {
		lines = append(lines, "/sbin/ifdown "+quote(l.Device)+" || true")
	}
	files, err := ifcfgLines(suseScripts, "suse", stale, links)
	if err != nil {
		return err
	}
	lines = append(lines, files...)
	for _, l := range links {
		lines = append(lines, "/sbin/ifup "+quote(l.Device))
	}
	return run(ctx, c, "set up networks", core.GuestCommand{Line: strict(lines), Sudo: true})
}

// networkManager writes a connection for every link. Unlike Vagrant it names no
// gateway, so that the default route stays with the NAT adapter.
func networkManager(ctx context.Context, c core.Communicator, links []link) error {
	stale, err := vgoFiles(ctx, c, connectionMark, connections+"/*.nmconnection")
	if err != nil {
		return err
	}
	if len(links) == 0 && len(stale) == 0 {
		return nil
	}
	current, err := output(ctx, c, "list the connections",
		core.GuestCommand{Line: "nmcli -t -f UUID,DEVICE connection show", Sudo: true})
	if err != nil {
		return err
	}
	var lines []string
	// The connection that holds one of these devices is replaced.
	for _, l := range links {
		for line := range strings.Lines(current) {
			id, device, _ := strings.Cut(strings.TrimSpace(line), ":")
			if device == l.Device {
				lines = append(lines,
					"nmcli d disconnect "+quote(l.Device)+" || true",
					"nmcli c delete "+quote(id)+" || true")
			}
		}
	}
	for _, file := range stale {
		lines = append(lines, "rm -f -- "+quote(file))
	}
	for _, l := range links {
		content, err := render("networkmanager", l)
		if err != nil {
			return err
		}
		lines = append(lines, writeFile(connections+"/"+l.Device+".nmconnection", content, "0600")...)
	}
	lines = append(lines, "nmcli c reload")
	for _, l := range links {
		lines = append(lines, "nmcli c up uuid "+quote(l.UUID))
	}
	return run(ctx, c, "set up networks with NetworkManager", core.GuestCommand{Line: strict(lines), Sudo: true})
}

// netctlMark starts the profiles of an earlier run.
const netctlMark = "# Generated by vgo"

// arch uses what runs: NetworkManager, systemd-networkd or else netctl.
func arch(ctx context.Context, c core.Communicator, links []link) error {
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
	stale, err := vgoFiles(ctx, c, netctlMark, "/etc/netctl/*")
	if err != nil {
		return err
	}
	if len(links) == 0 && len(stale) == 0 {
		return nil
	}
	netctl, err := succeeds(ctx, c, "command -v netctl >/dev/null", true)
	if err != nil {
		return err
	}
	if !netctl {
		return ErrNetworkUnsupported.With("reason", "none of NetworkManager, systemd-networkd and netctl is there")
	}
	var lines []string
	for _, file := range stale {
		profile := strings.TrimPrefix(file, "/etc/netctl/")
		lines = append(lines,
			"netctl disable "+quote(profile)+" || true",
			"rm -f -- "+quote(file))
	}
	for _, l := range links {
		content, err := render("netctl_"+l.kind(), l)
		if err != nil {
			return err
		}
		q := quote(l.Device)
		lines = append(lines, writeFile("/etc/netctl/"+l.Device, content, "0644")...)
		lines = append(lines, "ip link set "+q+" down", "netctl restart "+q, "netctl enable "+q)
	}
	return run(ctx, c, "set up networks with netctl", core.GuestCommand{Line: strict(lines), Sudo: true})
}

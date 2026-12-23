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

// darwin is macOS.
type darwin struct{ loginKeys }

var (
	_ core.Guest             = darwin{}
	_ core.HostnameSetter    = darwin{}
	_ core.NetworkConfigurer = darwin{}
	_ core.RsyncPreparer     = darwin{}
)

// Name returns Darwin.
func (darwin) Name() string { return Darwin }

// Halt asks the system to shut down.
func (darwin) Halt(ctx context.Context, c core.Communicator) error {
	return shutDown(ctx, c, "/sbin/shutdown -h now")
}

// SetHostname sets the three names of macOS; the one for the local network has
// no dots.
func (darwin) SetHostname(ctx context.Context, c core.Communicator, hostname string) error {
	short, err := checkHostname(hostname)
	if err != nil {
		return err
	}
	if err = resolveHostname(ctx, c, hostname, short, loopback); err != nil {
		return err
	}
	q := quote(hostname)
	set, err := succeeds(ctx, c, `test "$(hostname)" = `+q+` && test "$(scutil --get HostName)" = `+q, false)
	if err != nil || set {
		return err
	}
	return run(ctx, c, "set the hostname", core.GuestCommand{Sudo: true, Line: strict([]string{
		"scutil --set ComputerName " + q,
		"scutil --set HostName " + q,
		"scutil --set LocalHostName " + quote(short),
		"hostname " + q,
	})})
}

// PrepareRsync creates guestPath for the login user. macOS comes with rsync.
func (darwin) PrepareRsync(ctx context.Context, c core.Communicator, guestPath string) error {
	return prepareRsync(ctx, c, Darwin, core.GuestCommand{}, guestPath)
}

// darwinPorts returns the device and hardware address of every port in the
// output of "networksetup -listallhardwareports".
func darwinPorts(out string) map[string]string {
	found := map[string]string{}
	device := ""
	for line := range strings.Lines(out) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), ": ")
		switch key {
		case "Device":
			device = value
		case "Ethernet Address":
			if device != "" {
				found[device] = normalMAC(value)
			}
			device = ""
		}
	}
	return found
}

// serviceLine is "(1) Ethernet", and "(*) Ethernet" for one that is turned off;
// portLine, which follows it, is "(Hardware Port: Ethernet, Device: en0)".
var (
	serviceLine = regexp.MustCompile(`^\((\d+|\*)\) (.+)$`)
	portLine    = regexp.MustCompile(`^\(Hardware Port: .*, Device: ([^)]*)\)$`)
)

// darwinServices returns the name of the network service of every device in the
// output of "networksetup -listnetworkserviceorder".
func darwinServices(out string) map[string]string {
	found := map[string]string{}
	service := ""
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if m := portLine.FindStringSubmatch(line); m != nil {
			found[m[1]] = service
			service = ""
		} else if m := serviceLine.FindStringSubmatch(line); m != nil {
			service = m[2]
		}
	}
	return found
}

// ConfigureNetworks sets up the network service of each adapter, which macOS
// keeps over a restart.
func (darwin) ConfigureNetworks(ctx context.Context, c core.Communicator, networks []core.GuestNetwork) error {
	links, err := checkNetworks(networks)
	if err != nil || len(links) == 0 {
		return err
	}
	ports, err := output(ctx, c, "list the network interfaces", core.GuestCommand{
		Line: "networksetup -detectnewhardware >/dev/null 2>&1; networksetup -listallhardwareports", Sudo: true})
	if err != nil {
		return err
	}
	if err = nameDevices(links, darwinPorts(ports), bsdDevice); err != nil {
		return err
	}
	order, err := output(ctx, c, "list the network services", core.GuestCommand{
		Line: "networksetup -listnetworkserviceorder", Sudo: true})
	if err != nil {
		return err
	}
	services := darwinServices(order)
	var lines []string
	for _, l := range links {
		service := services[l.Device]
		if service == "" {
			return ErrNetwork.With("adapter", l.Adapter).
				With("reason", "macOS has no network service for "+l.Device)
		}
		q := quote(service)
		switch {
		case l.DHCP:
			lines = append(lines, "networksetup -setdhcp "+q)
		case l.IPv6:
			lines = append(lines, "networksetup -setv6manual "+q+" "+l.Address+" "+strconv.Itoa(l.Prefix))
		default:
			lines = append(lines, "networksetup -setmanual "+q+" "+l.Address+" "+l.Netmask)
		}
	}
	return run(ctx, c, "set up networks", core.GuestCommand{Line: strict(lines), Sudo: true})
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math/bits"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"github.com/NoobforAl/vgo/internal/core"
)

//go:embed templates/*.tmpl
var templateFiles embed.FS

var templates = template.Must(template.ParseFS(templateFiles, "templates/*.tmpl"))

// link is one interface to set up, as the templates see it. Every value is made
// by vgo or has been checked.
type link struct {
	Device  string
	MAC     string // aa:bb:cc:dd:ee:ff
	DHCP    bool
	IPv6    bool
	Address string
	Netmask string // IPv4 only, dotted
	Prefix  int
	UUID    string // of a NetworkManager connection
	Managed bool   // by NetworkManager, in an ifcfg file
}

// kind names the template of a link.
func (l link) kind() string {
	switch {
	case l.DHCP:
		return "dhcp"
	case l.IPv6:
		return "static6"
	}
	return "static"
}

func render(name string, data any) (string, error) {
	var out strings.Builder
	if err := templates.ExecuteTemplate(&out, name+".tmpl", data); err != nil {
		return "", fmt.Errorf("render the network template %s: %w", name, err)
	}
	return out.String(), nil
}

var macPattern = regexp.MustCompile(`^[0-9a-f]{12}$`)

// devicePattern is what Linux calls an interface, without anything a shell, a
// file name or a configuration file could take for more than a name.
var devicePattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,14}$`)

// checkNetwork turns a network into a link that has no device yet.
func checkNetwork(n core.GuestNetwork) (link, error) {
	bad := func(reason string) (link, error) {
		return link{}, ErrNetwork.With("adapter", n.Interface).With("reason", reason)
	}
	if n.Interface <= 0 {
		return bad("adapter 0 is the NAT adapter vgo connects through")
	}
	if !macPattern.MatchString(n.MAC) {
		return bad("its hardware address " + quote(n.MAC) + " is not twelve hexadecimal digits")
	}
	l := link{DHCP: n.DHCP, IPv6: n.IPv6}
	for i := 0; i < len(n.MAC); i += 2 {
		if i > 0 {
			l.MAC += ":"
		}
		l.MAC += n.MAC[i : i+2]
	}
	sum := sha256.Sum256([]byte("vgo connection " + n.MAC))
	sum[6], sum[8] = sum[6]&0x0f|0x80, sum[8]&0x3f|0x80 // a version 8 UUID
	id := hex.EncodeToString(sum[:16])
	l.UUID = id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]

	if n.DHCP {
		if n.IPv6 {
			return bad("DHCP for IPv6 is not supported yet")
		}
		return l, nil
	}
	address, err := netip.ParseAddr(n.IP)
	if err != nil || address.Zone() != "" || address.Is4In6() {
		return bad(quote(n.IP) + " is not an IP address")
	}
	if address.Is6() != n.IPv6 {
		return bad(quote(n.IP) + " is not of the expected IP version")
	}
	l.Address = address.String()
	if n.IPv6 {
		if n.Prefix < 1 || n.Prefix > 128 {
			return bad(fmt.Sprintf("%d is not an IPv6 prefix length", n.Prefix))
		}
		l.Prefix = n.Prefix
		return l, nil
	}
	mask, err := netip.ParseAddr(n.Netmask)
	if err != nil || !mask.Is4() {
		return bad(quote(n.Netmask) + " is not a netmask")
	}
	raw := mask.As4()
	value := binary.BigEndian.Uint32(raw[:])
	ones := bits.LeadingZeros32(^value)
	if ones == 0 || value != ^uint32(0)<<(32-ones) {
		return bad(quote(n.Netmask) + " is not a netmask")
	}
	l.Netmask, l.Prefix = mask.String(), ones
	return l, nil
}

// interfaces prints every network interface of the guest: its name, whether it
// is a device, and its hardware address.
const interfaces = `for i in /sys/class/net/*; do
  if test -r "$i/address"; then
    d=0
    test ! -e "$i/device" || d=1
    echo "${i##*/} $d $(cat "$i/address")"
  fi
done`

// findDevices gives each link the name of the interface with its address.
func findDevices(ctx context.Context, c core.Communicator, links []link) error {
	out, err := output(ctx, c, "list the network interfaces", core.GuestCommand{Line: interfaces})
	if err != nil {
		return err
	}
	for i := range links {
		// A bridge or a bond has the address of a device under it: the device
		// is wanted.
		var devices, others []string
		for line := range strings.Lines(out) {
			fields := strings.Fields(line)
			if len(fields) != 3 || !strings.EqualFold(fields[2], links[i].MAC) {
				continue
			}
			if fields[1] == "1" {
				devices = append(devices, fields[0])
			} else {
				others = append(others, fields[0])
			}
		}
		if len(devices) == 0 {
			devices = others
		}
		notFound := ErrInterface.With("mac", links[i].MAC)
		switch {
		case len(devices) == 0:
			return notFound.With("reason", "none has it")
		case len(devices) > 1:
			return notFound.With("reason", "several have it: "+strings.Join(devices, ", "))
		case !devicePattern.MatchString(devices[0]):
			return notFound.With("reason", "its name "+quote(devices[0])+" cannot be used")
		}
		links[i].Device = devices[0]
	}
	return nil
}

// ConfigureNetworks writes the settings of the interfaces where the system keeps
// them and brings the interfaces up. What an earlier run wrote is replaced.
// Interfaces with auto_config false are left alone, and the NAT adapter is never
// touched.
func (g networked) ConfigureNetworks(ctx context.Context, c core.Communicator, networks []core.GuestNetwork) error {
	var links []link
	seen := map[int]bool{}
	for _, n := range networks {
		if !n.AutoConfig {
			continue
		}
		l, err := checkNetwork(n)
		if err != nil {
			return err
		}
		if seen[n.Interface] {
			return ErrNetwork.With("adapter", n.Interface).With("reason", "it is listed twice")
		}
		seen[n.Interface] = true
		links = append(links, l)
	}
	if len(links) > 0 {
		if err := findDevices(ctx, c, links); err != nil {
			return err
		}
	}

	switch {
	case g.name == Alpine:
		return g.ifupdown(ctx, c, links)
	case g.name == Debian || g.name == Ubuntu:
		return g.debian(ctx, c, links)
	case g.redHat():
		return redhat(ctx, c, links)
	case g.name == Amazon:
		networkd, err := active(ctx, c, "systemd-networkd")
		if err != nil {
			return err
		}
		if networkd {
			return g.debian(ctx, c, links)
		}
		return redhat(ctx, c, links)
	case g.name == SUSE:
		return suse(ctx, c, links)
	case g.name == Arch:
		return arch(ctx, c, links)
	}
	return ErrNetworkUnsupported.With("reason", "the guest "+g.name+" is not known")
}

// active reports whether a systemd service runs.
func active(ctx context.Context, c core.Communicator, service string) (bool, error) {
	return succeeds(ctx, c, "systemctl -q is-active "+service+".service", true)
}

// managedByNetworkManager reports whether NetworkManager looks after a device.
func managedByNetworkManager(ctx context.Context, c core.Communicator, device string) (bool, error) {
	q := quote(device)
	return succeeds(ctx, c, "nmcli -t d show "+q+" >/dev/null 2>&1 && ! nmcli -t d show "+q+" | grep -q unmanaged", true)
}

// vgoFiles lists the files that match the pattern and contain a line that starts
// with marker: the ones an earlier run wrote.
func vgoFiles(ctx context.Context, c core.Communicator, marker, pattern string) ([]string, error) {
	out, err := output(ctx, c, "look for earlier network settings",
		core.GuestCommand{Line: "grep -l -- " + quote("^"+marker) + " " + pattern + " 2>/dev/null || true", Sudo: true})
	if err != nil {
		return nil, err
	}
	var files []string
	for line := range strings.Lines(out) {
		if file := strings.TrimSuffix(line, "\n"); file != "" {
			files = append(files, file)
		}
	}
	slices.Sort(files)
	return files, nil
}

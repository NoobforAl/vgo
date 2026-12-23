// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/core"
)

// probe prints, on Linux, the release files that say which system it is, and
// then /etc/os-release. On any other system it prints the name and release of
// the kernel and /etc/release, which Solaris has. The first shell of the
// machine may be any, so it is plain POSIX.
const probe = `s=$(uname -s)
if test "$s" = Linux; then
  for f in alpine-release openwrt_release altlinux-release arch-release pld-release photon-release \
    slackware-version gentoo-release redhat-release SuSE-release debian_version; do
    test ! -r "/etc/$f" || echo "file=$f"
  done
  test ! -e /run/current-system/nixos-version || echo "file=nixos-version"
  test ! -r /etc/os-release || cat /etc/os-release
else
  echo "system=$s"
  echo "kernel=$(uname -r)"
  test ! -r /etc/release || sed 's/^/release=/' /etc/release
fi`

// detectLimit is how long the machine has to say what it is. It has answered
// just before, so one that takes longer has frozen.
const detectLimit = 5 * time.Minute

// Detect returns the guest of the machine behind c. configured is
// config.vm.guest; when it is "", the machine is asked.
func Detect(ctx context.Context, c core.Communicator, configured string) (core.Guest, error) {
	return detectWithin(ctx, c, configured, detectLimit)
}

func detectWithin(ctx context.Context, c core.Communicator, configured string, limit time.Duration) (core.Guest, error) {
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	g, err := detect(limited, c, configured)
	if err != nil && ctx.Err() == nil && limited.Err() != nil {
		return nil, ErrNoAnswer.With("limit", limit).Wrap(err)
	}
	return g, err
}

func detect(ctx context.Context, c core.Communicator, configured string) (core.Guest, error) {
	if _, ok := c.(core.PowerShellCommunicator); ok {
		return detectWindows(ctx, c, configured)
	}
	if configured != "" {
		return configuredGuest(configured)
	}
	var out strings.Builder
	status, err := c.Execute(ctx, core.GuestCommand{Line: probe, Stdout: &out})
	if err != nil {
		return nil, err
	}
	name := identify(out.String())
	if status != 0 || name == "" {
		return nil, ErrNotDetected
	}
	return makers[name](name), nil
}

// detectWindows is Detect for a machine whose commands are PowerShell.
func detectWindows(ctx context.Context, c core.Communicator, configured string) (core.Guest, error) {
	switch strings.TrimPrefix(configured, ":") {
	case Windows:
		return newWindows(), nil
	case "":
	default:
		return nil, ErrNotWindows.With("value", configured)
	}
	status, err := c.Execute(ctx, core.GuestCommand{Line: windowsProbe})
	if err != nil {
		return nil, err
	}
	if status != 0 {
		return nil, ErrNotDetected
	}
	return newWindows(), nil
}

// linuxIDs are the guests by the ID of /etc/os-release. A system that has ended
// is the guest linux, whatever it was made from.
var linuxIDs = map[string]string{
	"alpine": Alpine, "debian": Debian, "ubuntu": Ubuntu, "rhel": RedHat,
	"centos": CentOS, "rocky": Rocky, "almalinux": Alma, "fedora": Fedora,
	"amzn": Amazon, "arch": Arch, "suse": SUSE, "sles": SUSE, "sled": SUSE,
	"sles_sap": SUSE, "opensuse": SUSE, "opensuse-leap": SUSE, "opensuse-tumbleweed": SUSE,
	"altlinux": Alt, "coreos": CoreOS, "flatcar": CoreOS, "elementary": Elementary,
	"gentoo": Gentoo, "kali": Kali, "linuxmint": Mint, "nixos": NixOS, "openwrt": OpenWrt,
	"photon": Photon, "pld": PLD, "slackware": Slackware, "tinycore": TinyCore,
	"trisquel": Trisquel, "funtoo": Linux,
}

// linuxLike are the guests by a word of ID_LIKE.
var linuxLike = map[string]string{
	"alpine": Alpine, "debian": Debian, "ubuntu": Ubuntu, "rhel": RedHat,
	"centos": RedHat, "fedora": RedHat, "suse": SUSE, "opensuse": SUSE, "arch": Arch,
	"altlinux": Alt, "coreos": CoreOS, "gentoo": Gentoo, "openwrt": OpenWrt,
	"slackware": Slackware,
}

// identify names the system from what probe printed, or returns "" for one vgo
// does not know. The more particular system comes first, and a system made from
// a known one is that one.
func identify(printed string) string {
	values := map[string]string{}
	var files []string
	var release strings.Builder
	for line := range strings.Lines(printed) {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		switch {
		case !found:
		case key == "file":
			files = append(files, value)
		case key == "release":
			release.WriteString(strings.ToLower(value) + "\n")
		default:
			values[key] = strings.ToLower(strings.Trim(value, `"'`))
		}
	}
	if system, ok := values["system"]; ok {
		return identifyOther(system, values["kernel"], release.String())
	}
	for _, sure := range []struct{ file, name string }{
		{"alpine-release", Alpine}, {"openwrt_release", OpenWrt}, {"nixos-version", NixOS},
	} {
		if slices.Contains(files, sure.file) {
			return sure.name
		}
	}

	name, known := linuxIDs[values["ID"]]
	// The Mint that is made from Debian has no Ubuntu in it.
	if name == Mint && values["ID_LIKE"] == "debian" {
		return Debian
	}
	if known {
		return name
	}
	for id := range strings.FieldsSeq(values["ID_LIKE"]) {
		if name, ok := linuxLike[id]; ok {
			return name
		}
	}
	for _, release := range []struct{ file, name string }{
		{"altlinux-release", Alt}, {"arch-release", Arch}, {"pld-release", PLD},
		{"photon-release", Photon}, {"slackware-version", Slackware}, {"gentoo-release", Gentoo},
		{"redhat-release", RedHat}, {"SuSE-release", SUSE}, {"debian_version", Debian},
	} {
		if slices.Contains(files, release.file) {
			return release.name
		}
	}
	return Linux
}

// identifyOther names a system that is not Linux. Everything is in lower case.
func identifyOther(system, kernel, release string) string {
	switch system {
	case "freebsd":
		return FreeBSD
	case "dragonfly":
		return DragonFly
	case "openbsd":
		return OpenBSD
	case "netbsd":
		return NetBSD
	case "darwin":
		return Darwin
	case "haiku":
		return Haiku
	case "vmkernel":
		return ESXi
	case "sunos":
		switch {
		case strings.Contains(release, "omnios"):
			return OmniOS
		case strings.Contains(release, "smartos"):
			return SmartOS
		case strings.Contains(release, "solaris 11"), kernel == "5.11":
			return Solaris11
		}
		return Solaris
	}
	if strings.Contains(system, "bsd") {
		return BSD
	}
	return ""
}

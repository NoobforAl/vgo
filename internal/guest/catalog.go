// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"slices"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/core"
)

// The names of the guests, which are also what config.vm.guest accepts.
const (
	Linux      = "linux"
	Alpine     = "alpine"
	Debian     = "debian"
	Ubuntu     = "ubuntu"
	RedHat     = "redhat" // also accepted as "rhel"
	CentOS     = "centos"
	Rocky      = "rocky"
	Alma       = "alma"
	Fedora     = "fedora"
	SUSE       = "suse"
	Arch       = "arch"
	Amazon     = "amazon"
	Alt        = "alt"
	CoreOS     = "coreos" // Flatcar; also accepted as "flatcar"
	Elementary = "elementary"
	Gentoo     = "gentoo"
	Kali       = "kali"
	Mint       = "mint"
	NixOS      = "nixos"
	OpenWrt    = "openwrt"
	Photon     = "photon"
	PLD        = "pld"
	Slackware  = "slackware"
	TinyCore   = "tinycore"
	Trisquel   = "trisquel"

	BSD       = "bsd" // one that none of the next four is
	FreeBSD   = "freebsd"
	DragonFly = "dragonflybsd"
	OpenBSD   = "openbsd"
	NetBSD    = "netbsd"
	Darwin    = "darwin"

	Solaris   = "solaris"   // 10 and older
	Solaris11 = "solaris11" // and what is made from illumos
	OmniOS    = "omnios"
	SmartOS   = "smartos"

	Haiku = "haiku"
	ESXi  = "esxi"
)

// aliases are other words for a guest.
var aliases = map[string]string{"rhel": RedHat, "flatcar": CoreOS}

// ended are the guests Vagrant knows whose systems are not made any more.
var ended = map[string]string{
	"atomic": "Project Atomic ended in 2019; a newer image-based Fedora is the guest fedora",
	"funtoo": "Funtoo ended in 2024; the guest linux does all but the setup of networks",
}

// Family names the guest that a system is made from, when what works there works
// here too: Kali is a Debian. Any other guest is its own family.
func Family(name string) string {
	switch name {
	case Kali:
		return Debian
	case Elementary, Mint, Trisquel:
		return Ubuntu
	case DragonFly:
		return FreeBSD
	}
	return name
}

// makers has every guest reached with SSH.
var makers = map[string]func(name string) core.Guest{
	Linux:  func(name string) core.Guest { return newLinux(name) },
	Alpine: newNetworked, Debian: newNetworked, Ubuntu: newNetworked, RedHat: newNetworked,
	CentOS: newNetworked, Rocky: newNetworked, Alma: newNetworked, Fedora: newNetworked,
	SUSE: newNetworked, Arch: newNetworked, Amazon: newNetworked, Alt: newNetworked,
	CoreOS: newNetworked, Elementary: newNetworked, Gentoo: newNetworked, Kali: newNetworked,
	Mint: newNetworked, NixOS: newNetworked, Photon: newNetworked, PLD: newNetworked,
	Slackware: newNetworked, TinyCore: newNetworked, Trisquel: newNetworked,

	BSD:       func(name string) core.Guest { return bsd{name: name} },
	FreeBSD:   newFreeBSD,
	DragonFly: newFreeBSD,
	OpenBSD:   func(name string) core.Guest { return knownBSD{bsd{name: name}} },
	NetBSD:    func(name string) core.Guest { return knownBSD{bsd{name: name}} },
	Darwin:    func(string) core.Guest { return darwin{} },

	Solaris: newSun, Solaris11: newSun, OmniOS: newSun, SmartOS: newSun,

	OpenWrt: func(string) core.Guest { return openwrt{} },
	Haiku:   func(string) core.Guest { return haiku{} },
	ESXi:    func(string) core.Guest { return esxi{} },
}

func newLinux(name string) guest {
	return guest{
		name:          name,
		kind:          Family(name),
		retryDelay:    mountDelay,
		rebootPoll:    time.Second,
		rebootProbe:   30 * time.Second,
		rebootTimeout: 2 * time.Minute,
	}
}

func newNetworked(name string) core.Guest { return networked{newLinux(name)} }

// configuredGuest is the guest that config.vm.guest names.
func configuredGuest(configured string) (core.Guest, error) {
	name := strings.TrimPrefix(configured, ":")
	if other, ok := aliases[name]; ok {
		name = other
	}
	if reason, ok := ended[name]; ok {
		return nil, ErrGuestEnded.With("value", configured).With("reason", reason)
	}
	build, ok := makers[name]
	if !ok {
		var names []string
		for name := range makers {
			names = append(names, name)
		}
		slices.Sort(names)
		return nil, ErrExplicitNotDetected.With("value", configured).With("accepted", strings.Join(names, ", "))
	}
	return build(name), nil
}

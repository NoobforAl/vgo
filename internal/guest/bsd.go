// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"context"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/core"
)

// bsd is a BSD system that vgo knows nothing more about: it can be shut down,
// and keys can be put in and taken out.
type bsd struct {
	loginKeys

	name string
}

// knownBSD is a BSD system whose name and networks can be set.
type knownBSD struct{ bsd }

// freeBSD can mount shared folders too, as only FreeBSD has guest additions for
// them.
type freeBSD struct{ knownBSD }

var (
	_ core.Guest               = bsd{}
	_ core.HostnameSetter      = knownBSD{}
	_ core.NetworkConfigurer   = knownBSD{}
	_ core.RsyncPreparer       = knownBSD{}
	_ core.SharedFolderMounter = freeBSD{}
)

func newFreeBSD(name string) core.Guest { return freeBSD{knownBSD{bsd{name: name}}} }

// loopback is the one address of a BSD that is sure to be on its loopback
// interface: Linux alone answers on all of 127.0.0.0/8.
const loopback = "127.0.0.1"

// rcFile holds the settings of FreeBSD, DragonFly and NetBSD.
const rcFile = "/etc/rc.conf"

// Name returns one of the names of catalog.go.
func (g bsd) Name() string { return g.name }

// Halt asks the system to shut down and to turn the power off.
func (g bsd) Halt(ctx context.Context, c core.Communicator) error {
	if g.name == OpenBSD {
		return shutDown(ctx, c, "/sbin/shutdown -p -h now")
	}
	return shutDown(ctx, c, "/sbin/shutdown -p now")
}

// SetHostname names the system by the whole name.
func (g knownBSD) SetHostname(ctx context.Context, c core.Communicator, hostname string) error {
	short, err := checkHostname(hostname)
	if err != nil {
		return err
	}
	if err = resolveHostname(ctx, c, hostname, short, loopback); err != nil {
		return err
	}
	file := rcFile
	if g.name == OpenBSD {
		file = "/etc/myname"
	}
	before, err := readFile(ctx, c, file)
	if err != nil {
		return err
	}
	after := hostname + "\n"
	if g.name != OpenBSD {
		after = withHostname(before, hostname)
	}
	var lines []string
	if before != after {
		lines = writeFile(file, after, "0644")
	}
	lines = append(lines, `test "$(hostname)" = `+quote(hostname)+" || hostname "+quote(hostname))
	return run(ctx, c, "set the hostname", core.GuestCommand{Line: strict(lines), Sudo: true})
}

// withHostname sets the hostname in the text of rc.conf, where the last line
// with a name counts.
func withHostname(content, hostname string) string {
	entry := `hostname="` + hostname + `"`
	var kept []string
	found := false
	for line := range strings.Lines(content) {
		line = strings.TrimSuffix(line, "\n")
		if strings.HasPrefix(strings.TrimSpace(line), "hostname=") {
			if found {
				continue
			}
			line, found = entry, true
		}
		kept = append(kept, line)
	}
	if !found {
		kept = append(kept, entry)
	}
	return strings.Join(kept, "\n") + "\n"
}

// rsyncInstall is how Vagrant installs rsync, but for the servers: OpenBSD and
// NetBSD use the one the system is set up with, when it is.
func (g bsd) rsyncInstall() string {
	switch g.name {
	case FreeBSD, DragonFly:
		return "pkg install -y rsync"
	case OpenBSD:
		return `if test ! -s /etc/installurl && test -z "$PKG_PATH"; then
  PKG_PATH="https://cdn.openbsd.org/pub/OpenBSD/$(uname -r)/packages/$(uname -p)/"; export PKG_PATH
fi
pkg_add -I rsync-- && command -v rsync >/dev/null`
	case NetBSD:
		return `PATH=$PATH:/usr/sbin:/usr/pkg/bin
if test -z "$PKG_PATH"; then
  PKG_PATH="https://cdn.netbsd.org/pub/pkgsrc/packages/NetBSD/$(uname -m)/$(uname -r | cut -d. -f1-2)/All"
fi
export PATH PKG_PATH
pkg_add rsync && command -v rsync >/dev/null`
	}
	return ""
}

// PrepareRsync installs rsync if it is missing and creates guestPath for the
// login user.
func (g knownBSD) PrepareRsync(ctx context.Context, c core.Communicator, guestPath string) error {
	return prepareRsync(ctx, c, g.name, core.GuestCommand{Line: g.rsyncInstall(), Sudo: true}, guestPath)
}

// vboxvfs is the filesystem of a VirtualBox shared folder on FreeBSD.
const vboxvfs = "vboxvfs"

// bsdMountedOn returns what "mount -p" says is mounted on a directory. It puts
// tabs between the fields and leaves blanks in a name as they are. The last line
// is the one that is visible.
func bsdMountedOn(table, directory string) (source, filesystem string, mounted bool) {
	for line := range strings.Lines(table) {
		fields := strings.FieldsFunc(line, func(r rune) bool { return r == '\t' })
		if len(fields) > 2 && fields[1] == directory {
			source, filesystem, mounted = fields[0], fields[2], true
		}
	}
	return source, filesystem, mounted
}

// MountSharedFolder mounts a VirtualBox shared folder, with the guest additions
// of the box.
func (g freeBSD) MountSharedFolder(ctx context.Context, c core.Communicator, m core.SharedMount) error {
	checked, err := checkMount(ctx, c, m)
	if err != nil {
		return err
	}
	q := quote(checked.directory)
	state, err := output(ctx, c, "create the directory of a shared folder",
		core.GuestCommand{Line: "mkdir -p -- " + q + " && realpath " + q + " && mount -p", Sudo: true})
	if err != nil {
		return err
	}
	resolved, table, _ := strings.Cut(state, "\n")
	source, filesystem, mounted := bsdMountedOn(table, resolved)
	if mounted && filesystem == vboxvfs {
		if source == m.Name {
			return nil
		}
		// Another share. If it is busy, the new one is mounted over it.
		if _, err := succeeds(ctx, c, "umount "+q, true); err != nil {
			return err
		}
	}
	options := slices.Concat(checked.options, []string{"uid=" + checked.uid, "gid=" + checked.gid})
	arguments := " " + vboxvfs + " -o " + quote(strings.Join(options, ",")) + " " + quote(m.Name) + " " + q
	if err := mountShare(ctx, c, arguments, mountDelay); err != nil || checked.readOnly {
		return err
	}
	return run(ctx, c, "finish mounting a shared folder",
		core.GuestCommand{Line: "chown " + checked.uid + ":" + checked.gid + " " + q, Sudo: true})
}

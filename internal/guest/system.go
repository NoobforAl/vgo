// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"context"
	"errors"
	"strings"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

// rsyncInstall is how rsync is installed, or "" when vgo does not know.
func (g guest) rsyncInstall() string {
	switch {
	case g.kind == Alpine:
		return "apk add --update-cache rsync"
	case g.kind == Debian || g.kind == Ubuntu:
		return "export DEBIAN_FRONTEND=noninteractive && apt-get -yqq update && apt-get -yqq install rsync"
	case g.redHat() || g.kind == Amazon:
		return "if command -v dnf >/dev/null; then dnf -y install rsync; else yum -y install rsync; fi"
	case g.kind == SUSE:
		return "zypper -n install rsync"
	case g.kind == Arch:
		return "pacman -Sy --noconfirm && pacman -S --noconfirm rsync"
	case g.kind == Alt:
		return "apt-get update -qq && apt-get install -y -qq rsync"
	}
	return ""
}

// PrepareRsync installs rsync if it is missing and creates guestPath for the
// login user.
func (g guest) PrepareRsync(ctx context.Context, c core.Communicator, guestPath string) error {
	install := core.GuestCommand{Line: g.rsyncInstall(), Sudo: true}
	if g.kind == TinyCore {
		// tce-load refuses to run as the superuser, and ends with a failure
		// when one of these is loaded already.
		install = core.GuestCommand{Line: "tce-load -wi acl attr rsync; command -v rsync >/dev/null 2>&1"}
	}
	return prepareRsync(ctx, c, g.name, install, guestPath)
}

// prepareRsync runs install, which is empty when vgo does not know how, if there
// is no rsync, and creates guestPath for the login user.
func prepareRsync(ctx context.Context, c core.Communicator, name string, install core.GuestCommand, guestPath string) error {
	directory, err := guestDirectory(guestPath, guestPath)
	if err != nil {
		return err
	}
	installed, err := succeeds(ctx, c, "command -v rsync >/dev/null 2>&1", false)
	if err != nil {
		return err
	}
	if !installed {
		if install.Line == "" {
			return ErrRsyncMissing.With("guest", name)
		}
		err = run(ctx, c, "install rsync", install)
		if err != nil {
			return err
		}
	}
	uid, err := userID(ctx, c, "")
	if err != nil {
		return err
	}
	gid, err := groupID(ctx, c, "", "")
	if err != nil {
		return err
	}
	if !number(uid) || !number(gid) {
		return ErrSharedFolder.With("name", quote(guestPath)).
			With("reason", "the machine did not give the numbers of the login user")
	}
	q := quote(directory)
	return run(ctx, c, "create the directory for rsync",
		core.GuestCommand{Line: "mkdir -p -- " + q + " && chown " + uid + ":" + gid + " " + q, Sudo: true})
}

// bootID differs after every start of a Linux kernel.
const bootID = "cat /proc/sys/kernel/random/boot_id"

// Reboot asks for a restart and returns once the old system has gone down or
// stopped answering.
func (g guest) Reboot(ctx context.Context, c core.Communicator) error {
	before, err := output(ctx, c, "read the boot id", core.GuestCommand{Line: bootID})
	if err != nil {
		return err
	}
	line := "reboot"
	ok, err := systemd(ctx, c)
	if err != nil {
		return err
	}
	if ok {
		line = "systemctl reboot"
	}
	if err := run(ctx, c, "restart", core.GuestCommand{Line: line, Sudo: true}); err != nil && !gone(err) {
		return err
	}

	waited, cancel := context.WithTimeout(ctx, g.rebootTimeout)
	defer cancel()
	for {
		var out strings.Builder
		one, stop := context.WithTimeout(waited, g.rebootProbe)
		status, err := c.Execute(one, core.GuestCommand{Line: bootID, Stdout: &out})
		stop()
		switch {
		case errors.Is(err, action.ErrInterrupted):
			return err
		case ctx.Err() != nil:
			return action.ErrInterrupted.Wrap(context.Cause(ctx))
		case waited.Err() != nil:
			return ErrRebootTimeout.With("time", g.rebootTimeout)
		case err != nil:
			return nil // it does not answer
		case status == 0 && strings.TrimSpace(out.String()) != "" && out.String() != before:
			return nil // the new system answers already
		}
		if err := pause(waited, g.rebootPoll); err != nil {
			if ctx.Err() == nil && waited.Err() != nil {
				return ErrRebootTimeout.With("time", g.rebootTimeout)
			}
			return err
		}
	}
}

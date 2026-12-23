// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"bytes"
	"context"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/core"
)

// sharedType is the filesystem of a VirtualBox shared folder.
const sharedType = "vboxsf"

// guestDirectory checks a directory named by the configuration and returns it in
// its shortest form.
func guestDirectory(name, directory string) (string, error) {
	bad := func(reason string) error {
		return ErrSharedFolder.With("name", quote(name)).With("reason", reason)
	}
	if strings.ContainsAny(directory, "\x00\r\n") {
		return "", bad("the guest path has a line break")
	}
	if !path.IsAbs(directory) {
		return "", bad("the guest path " + quote(directory) + " is not absolute")
	}
	clean := path.Clean(directory)
	if clean == "/" {
		return "", bad("the guest path is the root of the system")
	}
	return clean, nil
}

// plainArgument reports whether s cannot be taken for an option of a program.
func plainArgument(s string) bool {
	return !strings.HasPrefix(s, "-") && !strings.ContainsAny(s, "\x00\r\n")
}

func number(s string) bool {
	_, err := strconv.ParseUint(s, 10, 32)
	return err == nil
}

// checkedMount is a shared folder whose values are safe to use in a command.
type checkedMount struct {
	directory string
	options   []string // without uid and gid
	uid, gid  string
	readOnly  bool
}

// checkMount checks a shared folder and asks the machine who owns it.
func checkMount(ctx context.Context, c core.Communicator, m core.SharedMount) (checkedMount, error) {
	var out checkedMount
	bad := func(reason string) (checkedMount, error) {
		return out, ErrSharedFolder.With("name", quote(m.Name)).With("reason", reason)
	}
	directory, err := guestDirectory(m.Name, m.GuestPath)
	if err != nil {
		return out, err
	}
	out.directory = directory
	if m.Name == "" || !plainArgument(m.Name) {
		return bad("this is not a name of a share")
	}
	if !plainArgument(m.Owner) || !plainArgument(m.Group) {
		return bad("this is not a name of a user or group")
	}

	for _, option := range m.Options {
		if strings.ContainsAny(option, "\x00\r\n") {
			return bad("a mount option has a line break")
		}
		for one := range strings.SplitSeq(option, ",") {
			key, value, _ := strings.Cut(one, "=")
			switch {
			case one == "":
			case key == "uid" || key == "gid":
				if !number(value) {
					return bad("the mount option " + quote(one) + " needs a number")
				}
				if key == "uid" {
					out.uid = value
				} else {
					out.gid = value
				}
			default:
				out.readOnly = out.readOnly || one == "ro"
				out.options = append(out.options, one)
			}
		}
	}
	if out.uid == "" {
		if out.uid, err = userID(ctx, c, m.Owner); err != nil {
			return out, err
		}
	}
	if out.gid == "" {
		if out.gid, err = groupID(ctx, c, m.Group, m.Owner); err != nil {
			return out, err
		}
	}
	if !number(out.uid) || !number(out.gid) {
		return bad("the machine did not give the numbers of the owner and group")
	}
	return out, nil
}

// MountSharedFolder mounts a VirtualBox shared folder, with the guest additions
// of the box.
func (g guest) MountSharedFolder(ctx context.Context, c core.Communicator, m core.SharedMount) error {
	// The mount of busybox would mount the share of the part before the "#".
	if g.kind == Alpine && strings.Contains(m.Name, "#") {
		return ErrSharedFolder.With("name", quote(m.Name)).
			With("reason", `Alpine cannot mount a share with "#" in its name`)
	}
	checked, err := checkMount(ctx, c, m)
	if err != nil {
		return err
	}
	directory, uid, gid := checked.directory, checked.uid, checked.gid
	options := slices.Concat(checked.options, []string{"uid=" + uid, "gid=" + gid, "_netdev"})

	q := quote(directory)
	state, err := output(ctx, c, "create the directory of a shared folder",
		core.GuestCommand{Line: "mkdir -p -- " + q + " && readlink -f -- " + q + " && cat /proc/mounts", Sudo: true})
	if err != nil {
		return err
	}
	resolved, table, _ := strings.Cut(state, "\n")
	source, filesystem, mounted := mountedOn(table, resolved)
	if mounted && filesystem == sharedType {
		if source == m.Name {
			return nil
		}
		// Another share. If it is busy, the new one is mounted over it.
		if _, err := succeeds(ctx, c, "umount "+q, true); err != nil {
			return err
		}
	}

	arguments := " " + sharedType + " -o " + quote(strings.Join(options, ",")) + " " + quote(m.Name) + " " + q
	if err := mountShare(ctx, c, arguments, g.retryDelay); err != nil {
		return err
	}
	var lines []string
	if !checked.readOnly {
		lines = append(lines, "chown "+uid+":"+gid+" "+q)
	}
	// Old Ubuntu has services that wait for this event.
	lines = append(lines, `if test -x /sbin/initctl && command -v /sbin/init && /sbin/init 2>/dev/null --version | grep upstart; then
  /sbin/initctl emit --no-wait vagrant-mounted MOUNTPOINT=`+q+`
fi`)
	return run(ctx, c, "finish mounting a shared folder", core.GuestCommand{Line: strict(lines), Sudo: true})
}

// mountDelay is how long to wait before a mount is tried again.
const mountDelay = 5 * time.Second

// mountShare mounts, trying a few times: it can fail early after a boot. The
// arguments are those after "-t".
func mountShare(ctx context.Context, c core.Communicator, arguments string, delay time.Duration) error {
	flags := "-t"
	for attempt := 1; ; attempt++ {
		var stderr bytes.Buffer
		line := "mount " + flags + arguments
		status, err := c.Execute(ctx, core.GuestCommand{Line: line, Sudo: true, Stderr: &stderr})
		if err != nil {
			return err
		}
		if status == 0 {
			return nil
		}
		// A module built into the kernel: the helper asks for another call.
		if flags == "-t" && strings.Contains(stderr.String(), "-cit") {
			flags = "-cit"
			continue
		}
		if attempt >= 4 {
			return ErrMount.With("command", line).With("output", strings.TrimSpace(stderr.String()))
		}
		if err := pause(ctx, delay); err != nil {
			return err
		}
	}
}

// userID is the number of a user, or of the login user for "".
func userID(ctx context.Context, c core.Communicator, user string) (string, error) {
	if number(user) {
		return user, nil
	}
	line := "id -u"
	if user != "" {
		line += " " + quote(user)
	}
	out, err := output(ctx, c, "look up the owner of a shared folder", core.GuestCommand{Line: line})
	return strings.TrimSpace(out), err
}

// groupID is the number of a group, or of the login user's group for "". A group
// named like the owner that does not exist is the owner's group.
func groupID(ctx context.Context, c core.Communicator, group, owner string) (string, error) {
	const what = "look up the group of a shared folder"
	if number(group) {
		return group, nil
	}
	if group == "" {
		out, err := output(ctx, c, what, core.GuestCommand{Line: "id -g"})
		return strings.TrimSpace(out), err
	}
	out, err := output(ctx, c, what, core.GuestCommand{Line: "getent group " + quote(group)})
	if err == nil {
		// name:password:number:members
		if fields := strings.Split(strings.TrimSpace(out), ":"); len(fields) > 2 {
			return fields[2], nil
		}
		return "", nil
	}
	// Tiny Core has no getent.
	table, readErr := output(ctx, c, what, core.GuestCommand{Line: "cat /etc/group"})
	if readErr != nil {
		return "", readErr
	}
	for line := range strings.Lines(table) {
		if fields := strings.Split(strings.TrimSpace(line), ":"); len(fields) > 2 && fields[0] == group {
			return fields[2], nil
		}
	}
	if group != owner {
		return "", err
	}
	out, err = output(ctx, c, what, core.GuestCommand{Line: "id -g " + quote(owner)})
	return strings.TrimSpace(out), err
}

// mountedOn returns what /proc/mounts says is mounted on a directory. The last
// line is the one that is visible.
func mountedOn(table, directory string) (source, filesystem string, mounted bool) {
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace
	for line := range strings.Lines(table) {
		fields := strings.Fields(line)
		if len(fields) > 2 && unescape(fields[1]) == directory {
			source, filesystem, mounted = unescape(fields[0]), fields[2], true
		}
	}
	return source, filesystem, mounted
}

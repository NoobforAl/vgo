// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"bytes"
	"context"
	"net/netip"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/core"
)

// The errors of folders over the network.
var (
	ErrClientMissing = apperr.New("guest_folder_client_not_installed",
		"The program %{program} is not installed in the machine, and vgo does not know how to\n"+
			"install it in the guest %{guest}. Install it in the machine and try again.").
		WithClass("Vagrant::Errors::NFSClientNotInstalledInGuest")
	ErrNFSMount = apperr.New("guest_nfs_mount_failed",
		"Mounting NFS shared folders failed. This is most often caused by a firewall of\n"+
			"this computer that keeps the machine out, by the version of NFS (nfs_version,\n"+
			"nfs_udp), or by the NFS client of the machine. The command attempted was:\n\n"+
			"%{command}\n\nThe error output from the command was:\n\n%{output}").
		WithClass("Vagrant::Errors::NFSMountFailed")
	ErrSMBMount = apperr.New("guest_smb_mount_failed",
		"Mounting SMB shared folders failed. This is most often caused by a wrong user\n"+
			"name or password, or by a firewall of this computer that keeps the machine out\n"+
			"(on Windows, \"File and Printer Sharing\"). The command attempted was, without the\n"+
			"file of the credentials:\n\n%{command}\n\nThe error output from the command was:\n\n%{output}").
		WithClass("Vagrant::Errors::LinuxMountFailed")
)

var (
	_ core.NFSMounter = guest{}
	_ core.SMBMounter = guest{}
)

// mountAttempts is how often a mount over the network is tried: the network may
// come up a moment after the machine answers.
const mountAttempts = 4

// client is a program that mounts a filesystem, and how a system gets it.
type client struct {
	program                                    string
	alpine, debian, redHat, suse, arch, amazon string
}

const dnfOrYum = "if command -v dnf >/dev/null; then dnf -y install %; else yum -y install %; fi"

func redHatInstall(name string) string { return strings.ReplaceAll(dnfOrYum, "%", name) }

var (
	// The locks of NFS 3 need rpc.statd, which the other systems start when
	// something is mounted.
	nfsClient = client{
		program: "mount.nfs",
		alpine: "apk add --update-cache nfs-utils && rc-update add rpc.statd && " +
			"{ rc-service rpc.statd status >/dev/null 2>&1 || rc-service rpc.statd start; }",
		debian: "export DEBIAN_FRONTEND=noninteractive && apt-get -yqq update && apt-get -yqq install nfs-common",
		redHat: redHatInstall("nfs-utils"), amazon: redHatInstall("nfs-utils"),
		suse: "zypper -n install nfs-client",
		arch: "pacman -Sy --noconfirm && pacman -S --noconfirm nfs-utils && systemctl enable --now rpcbind",
	}
	cifsClient = client{
		program: "mount.cifs",
		alpine:  "apk add --update-cache cifs-utils",
		debian:  "export DEBIAN_FRONTEND=noninteractive && apt-get -yqq update && apt-get -yqq install cifs-utils",
		redHat:  redHatInstall("cifs-utils"), amazon: redHatInstall("cifs-utils"),
		suse: "zypper -n install cifs-utils",
		arch: "pacman -Sy --noconfirm && pacman -S --noconfirm cifs-utils",
	}
)

func (g guest) install(ctx context.Context, c core.Communicator, p client) error {
	// The directories of the superuser may not be on the path of another user.
	test := "PATH=\"$PATH:/usr/sbin:/sbin\" command -v " + p.program + " >/dev/null 2>&1"
	installed, err := succeeds(ctx, c, test, true)
	if err != nil || installed {
		return err
	}
	line := ""
	switch {
	case g.kind == Alpine:
		line = p.alpine
	case g.kind == Debian || g.kind == Ubuntu:
		line = p.debian
	case g.redHat():
		line = p.redHat
	case g.kind == Amazon:
		line = p.amazon
	case g.kind == SUSE:
		line = p.suse
	case g.kind == Arch:
		line = p.arch
	}
	if line == "" {
		return ErrClientMissing.With("program", p.program).With("guest", g.name)
	}
	return run(ctx, c, "install "+p.program, core.GuestCommand{Line: line, Sudo: true})
}

// InstallNFS installs the NFS client.
func (g guest) InstallNFS(ctx context.Context, c core.Communicator) error {
	return g.install(ctx, c, nfsClient)
}

// InstallSMB installs the SMB client.
func (g guest) InstallSMB(ctx context.Context, c core.Communicator) error {
	return g.install(ctx, c, cifsClient)
}

// upstartMounted tells old Ubuntu, which has services that wait for this event.
func upstartMounted(directory string) string {
	return `if test -x /sbin/initctl && command -v /sbin/init && /sbin/init 2>/dev/null --version | grep upstart; then
  /sbin/initctl emit --no-wait vagrant-mounted MOUNTPOINT=` + quote(directory) + `
fi`
}

// mountPoint creates the directory and reports whether source is mounted there
// already. Something else of the same kind is taken away first.
func mountPoint(ctx context.Context, c core.Communicator, directory, source string, kinds ...string) (bool, error) {
	q := quote(directory)
	state, err := output(ctx, c, "create the directory of a shared folder",
		core.GuestCommand{Line: "mkdir -p -- " + q + " && readlink -f -- " + q + " && cat /proc/mounts", Sudo: true})
	if err != nil {
		return false, err
	}
	resolved, table, _ := strings.Cut(state, "\n")
	found, filesystem, mounted := mountedOn(table, resolved)
	if !mounted || !slices.Contains(kinds, filesystem) {
		return false, nil
	}
	if found == source {
		return true, nil
	}
	// If it is busy, the new one is mounted over it.
	_, err = succeeds(ctx, c, "umount "+q, true)
	return false, err
}

// mountOptions checks options and splits them at the commas.
func mountOptions(name string, options []string) ([]string, error) {
	var out []string
	for _, option := range options {
		if strings.ContainsAny(option, "\x00\r\n") {
			return nil, ErrSharedFolder.With("name", quote(name)).With("reason", "a mount option has a line break")
		}
		for one := range strings.SplitSeq(option, ",") {
			if one != "" {
				out = append(out, one)
			}
		}
	}
	return out, nil
}

// inBrackets writes an IPv6 address as a mount source needs it.
func inBrackets(host string) string {
	if a, err := netip.ParseAddr(host); err == nil && a.Is6() {
		return "[" + host + "]"
	}
	return host
}

// attempt runs a script that mounts until it works. final says that trying
// again would not help. command is what the error shows.
func (g guest) attempt(ctx context.Context, c core.Communicator, script, command string,
	final func(output string) bool, failed *apperr.Error,
) error {
	for tried := 1; ; tried++ {
		var stderr bytes.Buffer
		status, err := c.Execute(ctx, core.GuestCommand{Line: script, Sudo: true, Stderr: &stderr})
		if err != nil {
			return err
		}
		if status == 0 {
			return nil
		}
		said := strings.TrimSpace(stderr.String())
		if tried >= mountAttempts || final(said) {
			return failed.With("command", command).With("output", said)
		}
		if err := pause(ctx, g.retryDelay); err != nil {
			return err
		}
	}
}

// MountNFS mounts a directory over NFS.
func (g guest) MountNFS(ctx context.Context, c core.Communicator, m core.NFSMount) error {
	directory, err := guestDirectory(m.GuestPath, m.GuestPath)
	if err != nil {
		return err
	}
	if m.Host == "" || !plainArgument(m.Host) || !strings.HasPrefix(m.HostPath, "/") || !plainArgument(m.HostPath) {
		return ErrSharedFolder.With("name", quote(m.GuestPath)).With("reason", "its address or host path cannot be used")
	}
	options, err := mountOptions(m.GuestPath, m.Options)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(options, func(o string) bool { return strings.HasPrefix(o, "retry=") }) {
		// mount.nfs would try for two minutes by itself, each time.
		options = append(options, "retry=0")
	}
	source := inBrackets(m.Host) + ":" + m.HostPath
	mounted, err := mountPoint(ctx, c, directory, source, "nfs", "nfs4")
	if err != nil || mounted {
		return err
	}
	line := "mount -t nfs -o " + quote(strings.Join(options, ",")) + " " + quote(source) + " " + quote(directory)
	refused := func(said string) bool {
		return strings.Contains(said, "access denied") || strings.Contains(said, "not supported") ||
			strings.Contains(said, "incorrect mount option")
	}
	if err := g.attempt(ctx, c, line, line, refused, ErrNFSMount); err != nil {
		return err
	}
	return run(ctx, c, "finish mounting a shared folder",
		core.GuestCommand{Line: strict([]string{upstartMounted(directory)}), Sudo: true})
}

// ReachableHost returns the first address that answers a ping of the machine, as
// Vagrant chooses it.
func (g guest) ReachableHost(ctx context.Context, c core.Communicator, addresses []string) (string, error) {
	for _, address := range addresses {
		if _, err := netip.ParseAddr(address); err != nil {
			continue
		}
		// Some systems let only the superuser send a ping.
		ok, err := succeeds(ctx, c, "ping -c1 -w1 -W1 "+quote(address)+" >/dev/null 2>&1", true)
		if err != nil {
			return "", err
		}
		if ok {
			return address, nil
		}
	}
	return "", nil
}

// MountSMB mounts a share over SMB. The credentials are in the text of the
// script, which the shell reads from its input, and then in a file that only the
// superuser can read and that is gone when the script ends, however it ends.
// They are never an argument of a program, where every user could see them.
func (g guest) MountSMB(ctx context.Context, c core.Communicator, m core.SMBMount) error {
	bad := func(reason string) error {
		return ErrSharedFolder.With("name", quote(m.GuestPath)).With("reason", reason)
	}
	directory, err := guestDirectory(m.GuestPath, m.GuestPath)
	if err != nil {
		return err
	}
	switch {
	case m.Host == "" || strings.ContainsAny(m.Host, "/\\ ") || !plainArgument(m.Host):
		return bad("the address of the computer cannot be used")
	case m.Share == "" || strings.ContainsAny(m.Share, `/\`) || !plainArgument(m.Share):
		return bad("this is not a name of a share")
	case !plainArgument(m.Owner) || !plainArgument(m.Group):
		return bad("this is not a name of a user or group")
	case m.Username == "" || m.Password == nil || strings.ContainsAny(m.Username+m.Domain, "\x00\r\n"):
		return bad("the user name or password cannot be used")
	}
	given, err := mountOptions(m.GuestPath, m.Options)
	if err != nil {
		return err
	}
	var (
		options  []string
		uid, gid string
	)
	for _, one := range given {
		key, value, _ := strings.Cut(one, "=")
		switch key {
		case "uid":
			uid = value
		case "gid":
			gid = value
		case "username", "user", "password", "pass", "password2", "pass2", "credentials", "cred", "domain", "dom", "workgroup":
			return bad("the mount option " + quote(key) + " is not for mount_options; use smb_username and smb_password")
		default:
			options = append(options, one)
		}
	}
	if uid == "" {
		if uid, err = userID(ctx, c, m.Owner); err != nil {
			return err
		}
	}
	if gid == "" {
		if gid, err = groupID(ctx, c, m.Group, m.Owner); err != nil {
			return err
		}
	}
	if !number(uid) || !number(gid) {
		return bad("the owner and group must be numbers, or names the machine knows")
	}
	options = append(options, "uid="+uid, "gid="+gid)

	source := "//" + inBrackets(m.Host) + "/" + m.Share
	mounted, err := mountPoint(ctx, c, directory, source, "cifs", "smb3")
	if err != nil || mounted {
		return err
	}
	// mount.cifs is called by its name: the mount of busybox does not call it.
	rest := quote(source) + " " + quote(directory) + " -o "
	joined := strings.Join(options, ",")
	command := "mount.cifs " + rest + quote(joined)
	refused := func(said string) bool {
		return strings.Contains(said, "error(13)") || strings.Contains(said, "error(22)")
	}
	// Only the text is made while the secret is open: running it may need the
	// secret of the connection.
	script := ""
	err = m.Password.Use(func(password []byte) error {
		if bytes.ContainsAny(password, "\x00\r\n") {
			return bad("the password has a line break")
		}
		lines := []string{"username=" + m.Username, "password=" + string(password)}
		if m.Domain != "" {
			lines = append(lines, "domain="+m.Domain)
		}
		for i, line := range lines {
			lines[i] = quote(line)
		}
		script = `(
umask 077
PATH="$PATH:/usr/sbin:/sbin"
f=$(mktemp /etc/smb_creds_vgo.XXXXXX) || exit 1
trap 'rm -f "$f"' EXIT
trap 'exit 1' HUP INT TERM
printf '%s\n' ` + strings.Join(lines, " ") + ` > "$f" || exit 1
mount.cifs ` + rest + `"credentials=$f",` + quote(joined) + `
)`
		return nil
	})
	if err != nil {
		return err
	}
	if err := g.attempt(ctx, c, script, command, refused, ErrSMBMount); err != nil {
		return err
	}
	return run(ctx, c, "finish mounting a shared folder",
		core.GuestCommand{Line: strict([]string{upstartMounted(directory)}), Sudo: true})
}

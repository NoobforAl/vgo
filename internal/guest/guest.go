// Package guest is what vgo can do with the operating system inside a machine.
// It knows Alpine, Debian, Ubuntu, the Red Hat family, SUSE, Arch and Amazon
// Linux. Any other Linux is the guest "linux", which has everything but the
// setup of networks. Windows is reached with WinRM only, and has no setup of
// networks, rsync or login by key. Other systems are not supported.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package guest

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	xssh "golang.org/x/crypto/ssh"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/communicator/ssh"
	"github.com/NoobforAl/vgo/internal/core"
)

// The names of the guests, which are also what config.vm.guest accepts.
const (
	Linux  = "linux"
	Alpine = "alpine"
	Debian = "debian"
	Ubuntu = "ubuntu"
	RedHat = "redhat" // also accepted as "rhel"
	CentOS = "centos"
	Rocky  = "rocky"
	Alma   = "alma"
	Fedora = "fedora"
	SUSE   = "suse"
	Arch   = "arch"
	Amazon = "amazon"
)

// The errors of the guests. Compare them with errors.Is.
var (
	ErrExplicitNotDetected = apperr.New("guest_explicit_not_detected",
		"The guest %{value} of config.vm.guest is not supported yet; accepted: linux, alpine, "+
			"debian, ubuntu, redhat (or rhel), centos, rocky, alma, fedora, suse, arch, amazon,\n"+
			"and windows with config.vm.communicator = \"winrm\"").
		WithClass("Vagrant::Errors::GuestExplicitNotDetected")
	ErrNotDetected = apperr.New("guest_not_detected",
		"The guest operating system of the machine could not be detected! vgo supports Linux guests,\n"+
			"and Windows guests with config.vm.communicator = \"winrm\".").
		WithClass("Vagrant::Errors::GuestNotDetected")
	ErrNotWindows = apperr.New("guest_not_windows",
		"The \"winrm\" communicator reaches Windows only, and config.vm.guest is %{value}.").
		WithClass("Vagrant::Errors::GuestExplicitNotDetected")
	ErrWindowsUnsupported = apperr.New(apperr.CodeUnsupported,
		"%{what} is not supported in a Windows guest.")
	ErrCommand = apperr.New("guest_command_failed",
		"A command in the guest (%{what}) ended with status %{status}: %{output}")
	ErrPublicKey = apperr.New("guest_bad_public_key",
		"This is not one authorized_keys line: %{reason}")
	ErrHostname = apperr.New("guest_bad_hostname",
		"The hostname %{hostname} cannot be set: %{reason}")
	ErrSharedFolder = apperr.New("guest_bad_shared_folder",
		"The shared folder %{name} cannot be set up: %{reason}")
	ErrMount = apperr.New("guest_virtualbox_mount_failed",
		"vgo was unable to mount VirtualBox shared folders. This is usually\n"+
			"because the filesystem \"vboxsf\" is not available. This filesystem is\n"+
			"made available via the VirtualBox Guest Additions and kernel module.\n"+
			"Please verify that these guest additions are properly installed in the\n"+
			"guest. This is not a bug in vgo and is usually caused by a faulty\n"+
			"box. For context, the command attempted was:\n\n%{command}\n\n"+
			"The error output from the command was:\n\n%{output}").
		WithClass("Vagrant::Errors::VirtualBoxMountFailed")
	ErrRsyncMissing = apperr.New("guest_rsync_not_installed",
		"rsync is not installed in the machine, and vgo does not know how to install it "+
			"in the guest %{guest}. Install it in the machine and try again.")
	ErrRebootTimeout = apperr.New("guest_reboot_timeout",
		"The machine did not go down within %{time} after it was asked to restart.")
	ErrNetwork = apperr.New("guest_bad_network",
		"The network of adapter %{adapter} cannot be set up: %{reason}")
	ErrInterface = apperr.New("guest_network_interface_not_found",
		"The guest has no single network interface with the address %{mac}: %{reason}")
	ErrNetworkUnsupported = apperr.New("guest_network_unsupported",
		"vgo cannot set up networks in this guest: %{reason}")
)

// guest is a Linux system of one of the names above.
type guest struct {
	name string
	// The waits; tests shorten them.
	retryDelay    time.Duration // before a mount or an ifup is tried again
	rebootPoll    time.Duration // between asking a restarting system
	rebootProbe   time.Duration // the most one question may take
	rebootTimeout time.Duration // the most the old system may take to go down
}

// networked is a guest whose networks vgo can set up.
type networked struct{ guest }

var (
	_ core.Guest               = guest{}
	_ core.HostnameSetter      = guest{}
	_ core.SharedFolderMounter = guest{}
	_ core.RsyncPreparer       = guest{}
	_ core.Rebooter            = guest{}
	_ core.NetworkConfigurer   = networked{}
)

func newGuest(name string) core.Guest {
	g := guest{
		name:          name,
		retryDelay:    5 * time.Second,
		rebootPoll:    time.Second,
		rebootProbe:   30 * time.Second,
		rebootTimeout: 2 * time.Minute,
	}
	if name == Linux {
		return g
	}
	return networked{g}
}

// Name returns one of the names above.
func (g guest) Name() string { return g.name }

// redHat reports whether the system is of the Red Hat family.
func (g guest) redHat() bool {
	switch g.name {
	case RedHat, CentOS, Rocky, Alma, Fedora:
		return true
	}
	return false
}

// run runs a command and makes a non-zero status an error.
func run(ctx context.Context, c core.Communicator, what string, command core.GuestCommand) error {
	var output bytes.Buffer
	command.Stderr = &output
	status, err := c.Execute(ctx, command)
	if err != nil {
		return err
	}
	if status != 0 {
		return ErrCommand.With("what", what).With("status", status).With("output", strings.TrimSpace(output.String()))
	}
	return nil
}

// output runs a command and returns what it printed.
func output(ctx context.Context, c core.Communicator, what string, command core.GuestCommand) (string, error) {
	var out bytes.Buffer
	command.Stdout = &out
	if err := run(ctx, c, what, command); err != nil {
		return "", err
	}
	return out.String(), nil
}

// succeeds reports whether a command ends with status 0.
func succeeds(ctx context.Context, c core.Communicator, line string, sudo bool) (bool, error) {
	status, err := c.Execute(ctx, core.GuestCommand{Line: line, Sudo: sudo})
	if err != nil {
		return false, err
	}
	return status == 0, nil
}

// strict is a script that stops at the first line that fails.
func strict(lines []string) string {
	return "(\nset -e\n" + strings.Join(lines, "\n") + "\n)"
}

// writeFile is the lines of a script that replace a file. The file keeps its
// inode, so a link or a mounted file stays one.
func writeFile(path, content, mode string) []string {
	return []string{
		"printf '%s' " + quote(content) + " > " + quote(path),
		"chmod " + mode + " " + quote(path),
	}
}

// quote makes s one word of a POSIX shell.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// pause waits, unless the context ends or vgo is interrupted.
func pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return action.ErrInterrupted.Wrap(context.Cause(ctx))
	case <-action.Interrupted(ctx):
		return action.ErrInterrupted
	}
}

// systemd reports whether systemd is the first process.
func systemd(ctx context.Context, c core.Communicator) (bool, error) {
	return succeeds(ctx, c, "ps -o comm= 1 | grep -q systemd", true)
}

// gone reports whether a command failed because the system went down under it.
func gone(err error) bool {
	return errors.Is(err, ssh.ErrDisconnected) || errors.Is(err, ssh.ErrNoExitStatus)
}

// Halt asks the system to shut down.
func (g guest) Halt(ctx context.Context, c core.Communicator) error {
	line := "poweroff"
	if g.name != Alpine {
		ok, err := systemd(ctx, c)
		if err != nil {
			return err
		}
		if ok {
			line = "systemctl poweroff"
		} else {
			line = "shutdown -h now"
		}
	}
	// The system may take the connection, or the command, down with it.
	if err := run(ctx, c, "shut down", core.GuestCommand{Line: line, Sudo: true}); err != nil && !gone(err) {
		return err
	}
	return nil
}

// keyLine checks an authorized_keys line and returns it without its line ending,
// with the key itself in base64.
func keyLine(publicKey string) (line, blob string, err error) {
	line = strings.TrimRight(publicKey, "\r\n")
	if strings.ContainsAny(line, "\r\n\x00") {
		return "", "", ErrPublicKey.With("reason", "it has several lines")
	}
	key, _, _, _, err := xssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return "", "", ErrPublicKey.With("reason", err.Error())
	}
	fields := strings.Fields(string(xssh.MarshalAuthorizedKey(key)))
	if len(fields) < 2 {
		return "", "", ErrPublicKey.With("reason", "it has no key")
	}
	return line, fields[1], nil
}

// InsertPublicKey adds the key to ~/.ssh/authorized_keys of the login user,
// once.
func (g guest) InsertPublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	line, _, err := keyLine(publicKey)
	if err != nil {
		return err
	}
	q := quote(line)
	// A file whose last line has no ending would swallow the new key.
	script := `f=~/.ssh/authorized_keys
mkdir -p ~/.ssh && chmod 0700 ~/.ssh &&
{ test ! -s "$f" || test -z "$(tail -c 1 "$f")" || echo >> "$f"; } &&
{ grep -qxF -- ` + q + ` "$f" 2>/dev/null || printf '%s\n' ` + q + ` >> "$f"; } &&
chmod 0600 "$f"`
	return run(ctx, c, "insert a public key", core.GuestCommand{Line: script})
}

// RemovePublicKey takes every line with the key out of
// ~/.ssh/authorized_keys, whatever its comment.
func (g guest) RemovePublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	_, blob, err := keyLine(publicKey)
	if err != nil {
		return err
	}
	// grep ends with 1 when no line is left, which is fine; with more, it
	// failed and the file must stay as it is.
	script := `f=~/.ssh/authorized_keys
if test -f "$f"; then
  (umask 077; grep -vF -- ` + quote(blob) + ` "$f" > "$f.vgo-tmp"; test $? -le 1) && mv "$f.vgo-tmp" "$f" && chmod 0600 "$f"
fi`
	return run(ctx, c, "remove a public key", core.GuestCommand{Line: script})
}

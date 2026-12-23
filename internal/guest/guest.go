// Package guest is what vgo can do with the operating system inside a machine.
// catalog.go lists the systems. A Linux that is not among them is the guest
// "linux", which has everything but the setup of networks. The BSDs, macOS,
// Solaris, Haiku, ESXi and OpenWrt have what Vagrant can do there; what is
// missing is an interface of core that the guest does not implement. Windows is
// reached with WinRM only, and has no setup of networks, rsync or login by key.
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

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/communicator/ssh"
	"github.com/NoobforAl/vgo/internal/core"
)

// The errors of the guests. Compare them with errors.Is.
var (
	ErrExplicitNotDetected = apperr.New("guest_explicit_not_detected",
		"The guest %{value} of config.vm.guest is not known; accepted: %{accepted}, "+
			"rhel (redhat), flatcar (coreos),\n"+
			"and windows with config.vm.communicator = \"winrm\"").
		WithClass("Vagrant::Errors::GuestExplicitNotDetected")
	ErrGuestEnded = apperr.New("guest_ended",
		"The guest %{value} of config.vm.guest is not supported: %{reason}").
		WithClass("Vagrant::Errors::GuestExplicitNotDetected")
	ErrNotDetected = apperr.New("guest_not_detected",
		"The guest operating system of the machine could not be detected! vgo supports Linux, BSD,\n"+
			"macOS, Solaris, Haiku and ESXi guests, and Windows guests with config.vm.communicator = \"winrm\".").
		WithClass("Vagrant::Errors::GuestNotDetected")
	ErrNoAnswer = apperr.New("guest_no_answer",
		"The machine did not say within %{limit} which operating system it runs. It may have frozen.\n"+
			"Look at its console, or restart it with \"vgo reload --force\".")
	ErrNotWindows = apperr.New("guest_not_windows",
		"The \"winrm\" communicator reaches Windows only, and config.vm.guest is %{value}.").
		WithClass("Vagrant::Errors::GuestExplicitNotDetected")
	ErrWindowsUnsupported = apperr.New(apperr.CodeNotImplemented,
		"%{what} is not implemented yet for a Windows guest.")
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
	ErrNixImport = apperr.New("guest_nixos_not_imported",
		"The NixOS configuration in the machine does not import %{file}, so vgo cannot change the\n"+
			"system. Add the file to \"imports\" in /etc/nixos/configuration.nix of the box.")
	ErrNetworkUnsupported = apperr.New("guest_network_unsupported",
		"vgo cannot set up networks in this guest: %{reason}")
)

// guest is a Linux system.
type guest struct {
	loginKeys

	name string
	// kind is the Family of the name, which decides what is done.
	kind string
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

// Name returns one of the names of catalog.go.
func (g guest) Name() string { return g.name }

// redHat reports whether the system is of the Red Hat family.
func (g guest) redHat() bool {
	switch g.kind {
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

// readFile returns a file of the guest, or "" when there is none. The path is
// one that vgo knows, and needs no quotes.
func readFile(ctx context.Context, c core.Communicator, path string) (string, error) {
	return output(ctx, c, "read "+path, core.GuestCommand{Line: "test ! -e " + path + " || cat " + path, Sudo: true})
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
	// As sd_booted(3) asks. Small systems, such as Photon, have no ps.
	return succeeds(ctx, c, "test -d /run/systemd/system", false)
}

// gone reports whether a command failed because the system went down under it.
func gone(err error) bool {
	return errors.Is(err, ssh.ErrDisconnected) || errors.Is(err, ssh.ErrNoExitStatus)
}

// Halt asks the system to shut down.
func (g guest) Halt(ctx context.Context, c core.Communicator) error {
	line := "poweroff"
	if g.kind != Alpine && g.kind != TinyCore {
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
	return shutDown(ctx, c, line)
}

// shutDown runs the command that turns the system off, which may take the
// connection, or the command itself, down with it.
func shutDown(ctx context.Context, c core.Communicator, line string) error {
	if err := run(ctx, c, "shut down", core.GuestCommand{Line: line, Sudo: true}); err != nil && !gone(err) {
		return err
	}
	return nil
}

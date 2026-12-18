// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/communicator/winrm"
	"github.com/NoobforAl/vgo/internal/core"
)

// Windows is the name of the guest reached with WinRM.
const Windows = "windows"

// windows is a Windows system. Its commands are PowerShell.
//
// It has none of the setup of networks, which Vagrant does with netsh, nor
// rsync, nor a login by key.
type windows struct {
	// The waits; tests shorten them.
	rebootPoll    time.Duration // between asking a restarting system
	rebootProbe   time.Duration // the most one question may take
	rebootTimeout time.Duration // the most a restart may take
}

var (
	_ core.Guest               = windows{}
	_ core.HostnameSetter      = windows{}
	_ core.SharedFolderMounter = windows{}
	_ core.Rebooter            = windows{}
)

func newWindows() windows {
	return windows{rebootPoll: 2 * time.Second, rebootProbe: time.Minute, rebootTimeout: 10 * time.Minute}
}

// Name returns "windows".
func (windows) Name() string { return Windows }

// windowsProbe succeeds on Windows only.
const windowsProbe = `if ($env:SystemRoot -and (Test-Path -LiteralPath $env:SystemRoot)) { exit 0 }
exit 1`

// lost reports whether a command failed because the system went down under it.
func lost(err error) bool {
	return errors.Is(err, winrm.ErrDisconnected) || errors.Is(err, winrm.ErrConnect)
}

// Halt asks the system to shut down, as Vagrant does.
func (g windows) Halt(ctx context.Context, c core.Communicator) error {
	// A shutdown that is already planned would keep this one from being taken.
	if _, err := c.Execute(ctx, core.GuestCommand{Line: "shutdown.exe /a 2>&1 | Out-Null\nexit 0"}); err != nil {
		return err
	}
	line := `shutdown.exe /s /t 1 /c "vgo halt" /f /d p:4:1
exit $LASTEXITCODE`
	if err := run(ctx, c, "shut down", core.GuestCommand{Line: line}); err != nil && !lost(err) {
		return err
	}
	return nil
}

// InsertPublicKey is not supported: WinRM logs in with a password.
func (windows) InsertPublicKey(context.Context, core.Communicator, string) error {
	return ErrWindowsUnsupported.With("what", "logging in with a key")
}

// RemovePublicKey is not supported.
func (windows) RemovePublicKey(context.Context, core.Communicator, string) error {
	return ErrWindowsUnsupported.With("what", "logging in with a key")
}

var computerName = regexp.MustCompile(`(?i)^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// ValidComputerName reports why Windows cannot be given a name, or "".
func ValidComputerName(name string) string {
	switch {
	case !computerName.MatchString(name):
		return "a Windows computer name has only letters, digits and inner hyphens, at most 63, and no dot"
	case strings.Trim(name, "0123456789") == "":
		return "a Windows computer name cannot be a number"
	}
	return ""
}

// renamed is the status of renameScript when the name takes effect at the next
// start.
const renamed = 3

// renameScript gives the computer the name in $name. Windows cuts %COMPUTERNAME%
// to 15 characters, so the host name is compared.
const renameScript = `if ([System.Net.Dns]::GetHostName() -eq $name) { exit 0 }
$answer = (Get-WmiObject -Class Win32_ComputerSystem).Rename($name).ReturnValue
if ($answer -ne 0) {
  [Console]::Error.WriteLine("Windows refused the name with the code $answer")
  exit 1
}
exit 3`

// SetHostname renames the computer and, as Windows needs for that, restarts it
// and waits for it to come back.
func (g windows) SetHostname(ctx context.Context, c core.Communicator, hostname string) error {
	if reason := ValidComputerName(hostname); reason != "" {
		return ErrHostname.With("hostname", quote(hostname)).With("reason", reason)
	}
	var problem strings.Builder
	status, err := c.Execute(ctx, core.GuestCommand{
		Line: "$name = " + winrm.Quote(hostname) + "\n" + renameScript, Stderr: &problem,
	})
	switch {
	case err != nil:
		return err
	case status == 0:
		return nil
	case status != renamed:
		return ErrCommand.With("what", "rename the computer").With("status", status).
			With("output", strings.TrimSpace(problem.String()))
	}
	return g.Reboot(ctx, c)
}

// startedAt says when the system started, which differs after every start.
const startedAt = "(Get-WmiObject -Class Win32_OperatingSystem).LastBootUpTime"

// rebootScript asks for a restart. 1115 and 1190 say that one is under way.
const rebootScript = `shutdown.exe /r /t 5 /f /d p:4:1 /c "vgo reboot"
if ($LASTEXITCODE -eq 1115 -or $LASTEXITCODE -eq 1190) { exit 0 }
exit $LASTEXITCODE`

// Reboot restarts the system and returns once the new one answers. Unlike on
// Linux it waits for the new system itself: a Windows that is shutting down
// still answers for a while, and may stop answering for a moment.
func (g windows) Reboot(ctx context.Context, c core.Communicator) error {
	before, err := output(ctx, c, "read when the system started", core.GuestCommand{Line: startedAt})
	if err != nil {
		return err
	}
	if err := run(ctx, c, "restart", core.GuestCommand{Line: rebootScript}); err != nil && !lost(err) {
		return err
	}

	waited, cancel := context.WithTimeout(ctx, g.rebootTimeout)
	defer cancel()
	for {
		var out strings.Builder
		one, stop := context.WithTimeout(waited, g.rebootProbe)
		status, err := c.Execute(one, core.GuestCommand{Line: startedAt, Stdout: &out})
		stop()
		switch {
		case errors.Is(err, action.ErrInterrupted) && waited.Err() == nil:
			return err
		case ctx.Err() != nil:
			return action.ErrInterrupted.Wrap(context.Cause(ctx))
		case waited.Err() != nil:
			return ErrRebootTimeout.With("time", g.rebootTimeout)
		case err != nil:
			// It is down, or starting. The next question is asked over a new
			// connection.
			if err := c.Close(); err != nil {
				return err
			}
		case status == 0 && strings.TrimSpace(out.String()) != "" && out.String() != before:
			return nil
		}
		if err := pause(waited, g.rebootPoll); err != nil {
			if ctx.Err() == nil && waited.Err() != nil {
				return ErrRebootTimeout.With("time", g.rebootTimeout)
			}
			return err
		}
	}
}

// mountScript is Vagrant's mount_volume.ps1: the shared folder $name of
// VirtualBox appears at $point as a link to \\vboxsvr\$name. Unlike Vagrant it
// fails when the share cannot be reached, instead of linking to nothing.
const mountScript = `$ErrorActionPreference = 'Stop'
$MountPoint = [System.IO.Path]::GetFullPath($point)
$Unc = '\\vboxsvr\' + $name
$ErrorActionPreference = 'Continue'
& net.exe use $name 2>&1 | Out-Null
$ErrorActionPreference = 'Stop'
if (-not (Test-Path -LiteralPath $Unc)) {
  [Console]::Error.WriteLine("$Unc cannot be reached; are the VirtualBox Guest Additions installed?")
  exit 1
}
$there = Get-Item -LiteralPath $MountPoint -Force -ErrorAction SilentlyContinue
if ($null -ne $there) {
  if (-not ($there.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
    [Console]::Error.WriteLine("$MountPoint already exists and is not a symbolic link")
    exit 1
  }
  & cmd.exe /c rd "$MountPoint"
  if ($LASTEXITCODE -ne 0) { exit 1 }
}
$parent = [System.IO.Path]::GetDirectoryName($MountPoint)
if ($parent -and -not (Test-Path -LiteralPath $parent)) {
  New-Item -Path $parent -ItemType Directory -Force | Out-Null
}
& cmd.exe /c mklink /D "$MountPoint" "$Unc" | Out-Null
exit $LASTEXITCODE`

// shellCharacters are those cmd.exe, which makes the link, acts on.
const shellCharacters = "&|<>^%!\"\x00\r\n"

// MountSharedFolder makes a VirtualBox shared folder appear at the guest path.
func (windows) MountSharedFolder(ctx context.Context, c core.Communicator, m core.SharedMount) error {
	bad := func(reason string) error {
		return ErrSharedFolder.With("name", quote(m.Name)).With("reason", reason)
	}
	switch {
	case m.Owner != "" || m.Group != "" || len(m.Options) > 0:
		return bad("a Windows guest takes no owner, group or mount options")
	case m.Name == "" || strings.ContainsAny(m.Name, shellCharacters+`\/`):
		return bad("this is not a name of a share")
	case m.GuestPath == "" || strings.ContainsAny(m.GuestPath, shellCharacters):
		return bad(`the guest path must not be empty or hold & | < > ^ % ! " or a line break`)
	}
	line := "$point = " + winrm.Quote(m.GuestPath) + "\n$name = " + winrm.Quote(m.Name) + "\n" + mountScript
	return run(ctx, c, "mount a shared folder", core.GuestCommand{Line: line})
}

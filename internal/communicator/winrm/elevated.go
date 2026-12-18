// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

// A command over WinRM runs in a network logon, which cannot do all that an
// administrator at the machine can. Vagrant runs a privileged command as a
// scheduled task with the password of the user, through the winrm-elevated gem.
// This does the same with the task scheduler's COM interface. The password goes
// to the machine on standard input, never on a command line, and is not written
// to a file there.

package winrm

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/core"
)

// elevatedFailure starts the line that says why the task did not run.
const elevatedFailure = "##vgo-elevated-error## "

// removeTimeout bounds taking away the task of an interrupted command.
const removeTimeout = 30 * time.Second

// elevatedBody runs $command, given in base64, as a task of $user.
const elevatedBody = `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$password = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($vgoSecret))
$directory = Join-Path $env:TEMP $name
$folder = $null
$offsets = @{}
$status = 1
function Send-VgoOutput($path, $to) {
  if (-not (Test-Path -LiteralPath $path)) { return }
  $file = [IO.File]::Open($path, 'Open', 'Read', 'ReadWrite')
  try {
    [void]$file.Seek([long]$offsets[$path], 'Begin')
    $file.CopyTo($to)
    $offsets[$path] = $file.Position
    $to.Flush()
  } finally { $file.Close() }
}
try {
  [void][IO.Directory]::CreateDirectory($directory)
  $script = Join-Path $directory 'command.ps1'
  $runner = Join-Path $directory 'run.cmd'
  $out = Join-Path $directory 'out.txt'
  $problem = Join-Path $directory 'err.txt'
  $code = Join-Path $directory 'code.txt'
  [IO.File]::WriteAllText($script, [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($command)), [Text.Encoding]::UTF8)
  $batch = "@echo off" + [Environment]::NewLine +
    "chcp 65001 >nul" + [Environment]::NewLine +
    "powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -OutputFormat Text -File ""$script"" >""$out"" 2>""$problem"" <nul" + [Environment]::NewLine +
    ">""$code.tmp"" echo %errorlevel%" + [Environment]::NewLine +
    "move /y ""$code.tmp"" ""$code"" >nul" + [Environment]::NewLine
  [IO.File]::WriteAllText($runner, $batch)

  $service = New-Object -ComObject 'Schedule.Service'
  $service.Connect()
  $folder = $service.GetFolder('\')
  $definition = $service.NewTask(0)
  $definition.RegistrationInfo.Description = 'A command of vgo that runs elevated.'
  $definition.Principal.RunLevel = 1
  $definition.Settings.ExecutionTimeLimit = $limit
  $definition.Settings.DisallowStartIfOnBatteries = $false
  $definition.Settings.StopIfGoingOnBatteries = $false
  $action = $definition.Actions.Create(0)
  $action.Path = 'cmd.exe'
  $action.Arguments = '/q /c ""' + $runner + '""'
  try { [void]$folder.RegisterTaskDefinition($name, $definition, 6, $user, $password, 1) }
  catch {
    if ($user -match '[\\@]') { throw }
    [void]$folder.RegisterTaskDefinition($name, $definition, 6, "$env:COMPUTERNAME\$user", $password, 1)
  }
  [void]$folder.GetTask($name).Run($null)

  $stdout = [Console]::OpenStandardOutput()
  $stderr = [Console]::OpenStandardError()
  $idle = 0
  while ($true) {
    $done = Test-Path -LiteralPath $code
    if (-not $done) {
      $task = $folder.GetTask($name)
      # 2 is queued, 4 is running
      if ($task.State -eq 2 -or $task.State -eq 4) { $idle = 0 } else { $idle++ }
      if ($idle -gt 20) { throw ('the scheduled task ended without running the command (last result 0x{0:X})' -f $task.LastTaskResult) }
    }
    Send-VgoOutput $out $stdout
    Send-VgoOutput $problem $stderr
    if ($done) { break }
    Start-Sleep -Milliseconds 500
  }
  $status = [int]([IO.File]::ReadAllText($code).Trim())
} catch {
  [Console]::Error.WriteLine('##vgo-elevated-error## ' + ($_.Exception.Message -replace '\s+', ' '))
} finally {
  if ($null -ne $folder) {
    try { $folder.GetTask($name).Stop(0) } catch {}
    try { $folder.DeleteTask($name, 0) } catch {}
  }
  Remove-Item -LiteralPath $directory -Recurse -Force -ErrorAction SilentlyContinue
}
exit $status`

// removeBody stops and removes the task $name and its files.
const removeBody = `$service = New-Object -ComObject 'Schedule.Service'
$service.Connect()
$folder = $service.GetFolder('\')
try { $folder.GetTask($name).Stop(0) } catch {}
try { $folder.DeleteTask($name, 0) } catch {}
Remove-Item -LiteralPath (Join-Path $env:TEMP $name) -Recurse -Force -ErrorAction SilentlyContinue`

func elevatedScript(name, user, limit, command string) string {
	return "$name = " + Quote(name) + "\n" +
		"$user = " + Quote(user) + "\n" +
		"$limit = " + Quote(limit) + "\n" +
		"$command = " + Quote(base64Text(command)) + "\n" + elevatedBody
}

// taskName is a name no other run of vgo gives a task.
func taskName() (string, error) {
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("name the task of an elevated command: %w", err)
	}
	return "vgo-elevated-" + hex.EncodeToString(random), nil
}

// elevated runs a command as a scheduled task.
func (c *Communicator) elevated(ctx context.Context, command core.GuestCommand) (int, error) {
	name, err := taskName()
	if err != nil {
		return -1, err
	}
	script := elevatedScript(name, c.cfg.Username.V, c.cfg.ExecutionTimeLimit.V, wrap(command.Line))
	said := &failureWriter{to: command.Stderr}
	sent := false
	status, err := c.run(ctx, execution{
		sent:   func() { sent = true },
		line:   encoded(bootstrap),
		stdin:  strings.NewReader(scriptInput(c.cfg.Password.V, script)),
		stdout: command.Stdout, stderr: said,
	})
	flushed := said.flush()
	switch {
	case err != nil:
		// A task goes on without the command that watched it.
		if sent {
			c.removeTask(name) //nolint:contextcheck // ctx has ended
		}
		return -1, err
	case said.reason != "":
		return -1, ErrElevated.With("reason", said.reason)
	case flushed != nil:
		return -1, ErrTransfer.With("from", "the output of the command").With("to", "its writer").
			With("reason", flushed.Error()).Wrap(flushed)
	}
	return status, nil
}

// removeTask takes the task of an ended or interrupted command away. It cannot
// fail the run, which has failed already.
func (c *Communicator) removeTask(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), removeTimeout)
	defer cancel()
	status, err := c.run(ctx, execution{line: encoded("$name = " + Quote(name) + "\n" + removeBody), tries: 1})
	if err != nil || status != 0 {
		c.m.UI().Warn("The scheduled task " + name + " may still run in the machine; vgo could not remove it.")
	}
}

// failureWriter passes lines on, except the one that says why a task did not
// run, which it keeps.
type failureWriter struct {
	to     io.Writer
	held   []byte
	reason string
	err    error
}

func (w *failureWriter) Write(p []byte) (int, error) {
	w.held = append(w.held, p...)
	for {
		at := bytes.IndexByte(w.held, '\n')
		if at < 0 {
			return len(p), nil
		}
		w.line(w.held[:at+1])
		w.held = w.held[at+1:]
	}
}

func (w *failureWriter) line(line []byte) {
	if reason, ok := strings.CutPrefix(string(line), elevatedFailure); ok {
		w.reason = strings.TrimSpace(reason)
		return
	}
	if w.to != nil && w.err == nil {
		_, w.err = w.to.Write(line)
	}
}

// flush passes on what did not end with a line.
func (w *failureWriter) flush() error {
	if len(w.held) > 0 {
		w.line(w.held)
		w.held = nil
	}
	return w.err
}

// SPDX-License-Identifier: MIT

package winrm

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes/winrmfake"
)

// The tests of this file run the scripts that vgo sends with the PowerShell of
// this computer, behind the fake endpoint: cmd.exe runs each command line, as a
// WinRM shell does. They show that the scripts work in Windows PowerShell, not
// that WinRM passes them on as the fake does.

// cmdRuns runs a command line with cmd.exe on this computer.
func cmdRuns(ctx context.Context, c winrmfake.Command) winrmfake.Result {
	cmd := exec.CommandContext(ctx, "cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + c.Line + `"`}
	cmd.Stdin = bytes.NewReader(c.Stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	result := winrmfake.Result{Stdout: stdout.String(), Stderr: stderr.String()}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		result.Exit = exit.ExitCode()
	case err != nil:
		result.Stderr, result.Exit = err.Error(), -1
	}
	return result
}

func powershell(t *testing.T, handler winrmfake.Handler) *Communicator {
	t.Helper()
	if testing.Short() {
		t.Skip("runs PowerShell")
	}
	if _, err := exec.LookPath("powershell.exe"); err != nil {
		t.Skip("there is no powershell.exe")
	}
	_, c, _ := fake(t, winrmfake.Options{Handler: handler})
	return c
}

func TestPowerShellExitStatus(t *testing.T) {
	c := powershell(t, cmdRuns)
	for _, tt := range []struct {
		line   string
		status int
		stdout string
		stderr string
	}{
		{line: "Write-Output 'fine'", stdout: "fine\r\n"},
		{line: "exit 7", status: 7},
		{line: "Write-Output a; exit 0", stdout: "a\r\n"},
		{line: "cmd /c exit 5", status: 5},
		{line: "cmd /c exit 5; Write-Output 'went on'", stdout: "went on\r\n"},
		{line: "Get-Item C:\\vgo-no-such-file", status: 1, stderr: "vgo-no-such-file"},
		{line: "throw 'broken'", status: 1, stderr: "broken"},
		{line: "Write-Output (", status: 1},
		{line: "[Console]::Error.WriteLine('to stderr')", stderr: "to stderr"},
		{line: `Write-Output "héllo ‘quoted’ 漢"`, stdout: "héllo ‘quoted’ 漢\r\n"},
		{line: "[Console]::Out.Write(" + Quote("it's ‘a’ ‚b‛ $env:X `n") + ")", stdout: "it's ‘a’ ‚b‛ $env:X `n"},
	} {
		status, out, problem := run(t, c, core.GuestCommand{Line: tt.line})
		if status != tt.status || out != tt.stdout && tt.status == 0 || !strings.Contains(problem, tt.stderr) {
			t.Errorf("%s: status %d, stdout %q, stderr %q", tt.line, status, out, problem)
		}
		if strings.Contains(problem, "CLIXML") {
			t.Errorf("%s: stderr is CLIXML", tt.line)
		}
	}
}

func TestPowerShellLongScript(t *testing.T) {
	c := powershell(t, cmdRuns)
	long := strings.Repeat("é", 20000)
	status, out, problem := run(t, c, core.GuestCommand{Line: "$x = '" + long + "'\nWrite-Output $x.Length\nexit 4"})
	if status != 4 || out != "20000\r\n" {
		t.Errorf("status %d, stdout %q, stderr %q", status, out, problem)
	}
}

func TestPowerShellCopies(t *testing.T) {
	c := powershell(t, cmdRuns)
	big := strings.Repeat("\x00\x01\xff binary", 30000)
	from := tree(t, map[string]string{"a's file.txt": "one", "sub dir/big.bin": big, "empty": "", "‘é’/x": "x"})
	guest := filepath.Join(t.TempDir(), "guest [1]")

	if err := c.Upload(limited(t), from, guest); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"a's file.txt": "one", "sub dir/big.bin": big, "empty": "", "‘é’/x": "x",
	} {
		got, err := os.ReadFile(filepath.Join(guest, "site", filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Errorf("%s: %d bytes, %v", name, len(got), err)
		}
	}

	// A file goes into a directory that is there, and takes the place of one.
	file := filepath.Join(from, "a's file.txt")
	for _, to := range []string{guest, filepath.Join(guest, "a's file.txt")} {
		if err := c.Upload(limited(t), file, to); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(guest, "a's file.txt")); err != nil || string(got) != "one" {
		t.Errorf("got %q, %v", got, err)
	}

	back := filepath.Join(t.TempDir(), "back")
	if err := c.Download(limited(t), filepath.Join(guest, "site", "sub dir", "big.bin"), back); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(back); err != nil || string(got) != big {
		t.Errorf("downloaded %d bytes, %v", len(got), err)
	}

	if err := c.Download(limited(t), guest, back); !errors.Is(err, ErrTransfer) ||
		!strings.Contains(err.Error(), "it is a directory") {
		t.Errorf("a directory: %v", err)
	}
	if err := c.Download(limited(t), filepath.Join(guest, "none"), back); !errors.Is(err, ErrTransfer) {
		t.Errorf("a missing file: %v", err)
	}
	// A file stands where the directory of the destination would be.
	if err := c.Upload(limited(t), file, filepath.Join(guest, "a's file.txt", "below")); err == nil {
		t.Error("uploaded below a file")
	}
}

// fakeScheduler stands for the task scheduler: running its task runs the
// action at once, so nothing is scheduled on this computer.
const fakeScheduler = `$global:vgoUser = ''
function New-Object([switch]$ComObject, $Name) {
  if (-not $ComObject -or $Name -ne 'Schedule.Service') { throw "unexpected New-Object $Name" }
  $service = [pscustomobject]@{}
  $service | Add-Member ScriptMethod Connect { }
  $service | Add-Member ScriptMethod NewTask {
    $definition = [pscustomobject]@{ RegistrationInfo = [pscustomobject]@{ Description = '' }
      Principal = [pscustomobject]@{ RunLevel = 0 }
      Settings = [pscustomobject]@{ ExecutionTimeLimit = ''; DisallowStartIfOnBatteries = $true; StopIfGoingOnBatteries = $true }
      Actions = [pscustomobject]@{} }
    $definition.Actions | Add-Member ScriptMethod Create { $global:vgoAction = [pscustomobject]@{ Path = ''; Arguments = '' }; $global:vgoAction }
    $definition
  }
  $service | Add-Member ScriptMethod GetFolder {
    $folder = [pscustomobject]@{}
    $folder | Add-Member ScriptMethod RegisterTaskDefinition {
      if ($args[4] -cne "s3cret pass'word") { throw 'The user name or password is incorrect.' }
      $global:vgoUser = $args[3]
    }
    $folder | Add-Member ScriptMethod GetTask {
      $task = [pscustomobject]@{ State = 3; LastTaskResult = 0 }
      $task | Add-Member ScriptMethod Run { Start-Process -FilePath $global:vgoAction.Path -ArgumentList $global:vgoAction.Arguments -NoNewWindow -Wait }
      $task | Add-Member ScriptMethod Stop { }
      $task
    }
    $folder | Add-Member ScriptMethod DeleteTask { [Console]::Out.WriteLine("deleted as $global:vgoUser") }
    $folder
  }
  $service
}
`

// withScheduler runs a command whose script uses the task scheduler with the
// fake one in its place.
func withScheduler(before string) winrmfake.Handler {
	return func(ctx context.Context, c winrmfake.Command) winrmfake.Result {
		script := before + c.Script()
		return cmdRuns(ctx, winrmfake.Command{
			Line: encoded(bootstrap), Stdin: []byte(scriptInput(c.Secret(), script)),
		})
	}
}

func TestPowerShellElevated(t *testing.T) {
	c := powershell(t, withScheduler(fakeScheduler))
	line := `Write-Output "as an administrator ‘é’"; [Console]::Error.WriteLine('a note'); exit 9`
	status, out, problem := run(t, c, core.GuestCommand{Line: line, Sudo: true})
	if status != 9 || !strings.Contains(out, "as an administrator ‘é’") || !strings.Contains(problem, "a note") {
		t.Errorf("status %d, stdout %q, stderr %q", status, out, problem)
	}
	if !strings.Contains(out, "deleted as vagrant") {
		t.Errorf("the task was not removed: %q", out)
	}

	status, _, problem = run(t, c, core.GuestCommand{Line: "cmd /c exit 6", Sudo: true})
	if status != 6 {
		t.Errorf("status %d, stderr %q", status, problem)
	}

	// A task scheduler that refuses the password says so, and the command
	// does not run. The connection still has the right one.
	c.cfg.Password.V = "wrong"
	_, err := c.Execute(limited(t), core.GuestCommand{Line: "exit 0", Sudo: true})
	if !errors.Is(err, ErrElevated) || !strings.Contains(err.Error(), "password is incorrect") {
		t.Errorf("got %v", err)
	}
}

// parses reports the errors PowerShell finds in a script.
func parses(t *testing.T, c *Communicator, name, script string) {
	t.Helper()
	line := "$errors = $null\n" +
		"[void][System.Management.Automation.Language.Parser]::ParseInput([Text.Encoding]::UTF8.GetString(" +
		"[Convert]::FromBase64String('" + base64Text(script) + "')), [ref]$null, [ref]$errors)\n" +
		"$errors | ForEach-Object { '{0}: {1}' -f $_.Extent.StartLineNumber, $_.Message }"
	if status, out, problem := run(t, c, core.GuestCommand{Line: line}); status != 0 || out != "" {
		t.Errorf("%s: %d %s %s", name, status, out, problem)
	}
}

func TestPowerShellParsesTheScripts(t *testing.T) {
	c := powershell(t, cmdRuns)
	for name, script := range map[string]string{
		"bootstrap": bootstrap, "upload": wrap(uploadScript), "download": wrap(downloadScript),
		"elevated": elevatedScript("vgo-elevated-0", "u", "PT2H", "exit 0"), "remove": removeBody,
	} {
		parses(t, c, name, script)
	}
}

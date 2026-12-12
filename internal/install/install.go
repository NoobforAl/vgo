// Package install knows how to install the tools vgo depends on. It only ever
// acts on a fixed list of tools: nothing typed by a user reaches a command line.
package install

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/process"
)

// Errors raised by this package. Callers compare codes.
var (
	ErrUnknownTool = apperr.New("install_unknown_tool",
		"vgo cannot install %{tool}. It can install: %{tools}.")
	ErrUnsupportedOS = apperr.New(apperr.CodeUnsupported,
		"Installing %{tool} on %{os} is not supported yet. To do it yourself:\n\n%{steps}")
	ErrWingetMissing = apperr.New("install_winget_missing",
		"winget was not found. Install or update \"App Installer\" from the Microsoft\n"+
			"Store, open a new terminal and try again.")
	ErrPowerShellMissing = apperr.New("install_powershell_missing",
		"powershell was not found. It is needed to enable Windows features. Add\n"+
			"Windows PowerShell to PATH and try again.")
	ErrElevationCancelled = apperr.New("install_elevation_cancelled",
		"The Windows permission prompt was cancelled, so %{tool} was not installed.\n"+
			"Run the command again and accept the prompt, or use an administrator terminal.")
	ErrInstallerFailed = apperr.New("install_installer_failed",
		"Installing %{tool} failed with exit code %{code}.\n%{hint}")
	ErrRunFailed = apperr.New("install_run_failed",
		"The installer for %{tool} could not be run")
)

// Tool is something vgo can install.
type Tool struct {
	Name    string
	Summary string
	// Notes are the licence and caveats to show before installing.
	Notes []string

	wingetID string            // set for winget packages
	cmdlet   string            // set for Windows features
	manual   map[string]string // manual steps by GOOS
	failHint string            // extra advice when the installer fails
}

var tools = []Tool{
	{
		Name:    "virtualbox",
		Summary: "Oracle VirtualBox",
		Notes: []string{
			"Licence: GPL-3.0.",
			"The Extension Pack is not installed: it has a separate licence.",
		},
		wingetID: "Oracle.VirtualBox",
		manual: map[string]string{
			"linux":  "Install VirtualBox with your distribution's package manager, or see\nhttps://www.virtualbox.org/wiki/Linux_Downloads",
			"darwin": "Download the installer from https://www.virtualbox.org/wiki/Downloads",
		},
	},
	{
		Name:    "docker",
		Summary: "Docker Desktop",
		Notes: []string{
			"Licence: proprietary (Docker Subscription Service Agreement).",
			"Larger companies need a paid subscription.",
		},
		wingetID: "Docker.DockerDesktop",
		manual: map[string]string{
			"linux":  "Follow https://docs.docker.com/engine/install/",
			"darwin": "Follow https://docs.docker.com/desktop/setup/install/mac-install/",
		},
	},
	{
		Name:    "hyperv",
		Summary: "Hyper-V (Windows feature)",
		Notes: []string{
			"Part of Windows and covered by your Windows licence.",
			"Needs administrator rights and a reboot.",
			"Not available on Windows Home editions.",
			"Enabling it can slow VirtualBox.",
		},
		cmdlet: "Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All -NoRestart",
		manual: map[string]string{
			"linux":  "Hyper-V exists only on Windows. On Linux, use KVM or VirtualBox.",
			"darwin": "Hyper-V exists only on Windows. On macOS, use VirtualBox.",
		},
		failHint: "Windows Home editions do not include Hyper-V.",
	},
	{
		Name:    "openssh",
		Summary: "OpenSSH client (Windows capability)",
		Notes: []string{
			"Licence: BSD-style (OpenSSH), shipped by Microsoft with Windows.",
			"Needs administrator rights.",
		},
		cmdlet: "Add-WindowsCapability -Online -Name OpenSSH.Client~~~~0.0.1.0",
		manual: map[string]string{
			"linux":  "Install the OpenSSH client with your package manager, for example\nsudo apt install openssh-client",
			"darwin": "macOS includes OpenSSH. Check that /usr/bin is on your PATH.",
		},
	},
}

// Tools returns every tool that can be installed.
func Tools() []Tool { return slices.Clone(tools) }

// Lookup returns the tool with exactly this name.
func Lookup(name string) (Tool, error) {
	names := make([]string, len(tools))
	for i, t := range tools {
		if t.Name == name {
			return t, nil
		}
		names[i] = t.Name
	}
	return Tool{}, ErrUnknownTool.With("tool", fmt.Sprintf("%q", name)).With("tools", strings.Join(names, ", "))
}

// CheckOS reports whether vgo can install the tool on goos.
func (t Tool) CheckOS(goos string) error {
	if goos == "windows" {
		return nil
	}
	steps, ok := t.manual[goos]
	if !ok {
		steps = "See the documentation of " + t.Summary + " for your system."
	}
	return ErrUnsupportedOS.With("tool", t.Name).With("os", goos).With("steps", steps)
}

// Options change how a tool is installed.
type Options struct {
	AcceptLicense  bool // accept winget's package and source agreements
	NonInteractive bool // nobody can answer the installer's questions
	Admin          bool // vgo already has administrator rights
}

// Plan is one installation, decided but not yet run.
type Plan struct {
	Tool    Tool
	Options Options
}

// Plan returns how the tool would be installed on Windows.
func (t Tool) Plan(o Options) Plan { return Plan{Tool: t, Options: o} }

// Elevates reports whether running the plan shows the Windows permission prompt.
// winget installers ask for rights themselves.
func (p Plan) Elevates() bool { return p.Tool.cmdlet != "" && !p.Options.Admin }

// Display is the command shown to the user.
func (p Plan) Display() string {
	if p.Tool.cmdlet != "" {
		return p.Tool.cmdlet
	}
	return "winget " + strings.Join(p.wingetArgs(), " ")
}

func (p Plan) wingetArgs() []string {
	args := []string{"install", "--id", p.Tool.wingetID, "--exact"}
	if p.Options.AcceptLicense {
		args = append(args, "--accept-package-agreements", "--accept-source-agreements")
	}
	if p.Options.NonInteractive {
		args = append(args, "--disable-interactivity")
	}
	return args
}

// Job is a plan whose program has been found.
type Job struct {
	plan   Plan
	runner process.Runner
	path   string
	args   []string
}

// Prepare finds the program the plan needs. Nothing is run.
func (p Plan) Prepare(r process.Runner) (Job, error) {
	program, missing := "winget", ErrWingetMissing
	if p.Tool.cmdlet != "" {
		program, missing = "powershell", ErrPowerShellMissing
	}
	path, err := r.LookPath(program)
	if err != nil {
		return Job{}, missing.Wrap(err)
	}
	job := Job{plan: p, runner: r, path: path}
	switch {
	case p.Tool.cmdlet == "":
		job.args = p.wingetArgs()
	case p.Elevates():
		job.args = powerShellArgs(elevateScript(featureScript(p.Tool.cmdlet)))
	default:
		job.args = powerShellArgs(featureScript(p.Tool.cmdlet))
	}
	return job, nil
}

// Outcome is how a successful run ended.
type Outcome string

// Outcomes of Job.Run.
const (
	Installed        Outcome = "installed"
	AlreadyInstalled Outcome = "already-installed"
	RebootRequired   Outcome = "reboot-required"
)

// Exit codes with a special meaning.
const (
	exitRebootRequired     = 3010 // ERROR_SUCCESS_REBOOT_REQUIRED
	exitElevationCancelled = 1223 // ERROR_CANCELLED

	// From winget's published return codes.
	wingetNoUpgrade        uint32 = 0x8A15002B
	wingetAlreadyInstalled uint32 = 0x8A150061
	wingetRebootToFinish   uint32 = 0x8A150109
)

// Run installs the tool, streaming the installer's output. stdin is passed to
// winget, which may ask questions, unless the plan is non-interactive.
func (j Job) Run(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) (Outcome, error) {
	name := j.plan.Tool.Name
	cmd := process.Command{Path: j.path, Args: j.args, Stdout: stdout, Stderr: stderr}
	if j.plan.Tool.cmdlet == "" && !j.plan.Options.NonInteractive {
		cmd.Stdin = stdin
	}
	res, err := j.runner.Run(ctx, cmd)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("install %s: %w", name, err)
		}
		return "", ErrRunFailed.With("tool", name).Wrap(err)
	}
	code := res.ExitCode
	if code == 0 {
		return Installed, nil
	}
	if j.plan.Tool.cmdlet == "" {
		// Exit codes are 32 bits wide; winget's are HRESULTs.
		hresult := uint32(code) // #nosec G115 -- keeping the low 32 bits is intended
		switch hresult {
		case wingetNoUpgrade, wingetAlreadyInstalled:
			return AlreadyInstalled, nil
		case wingetRebootToFinish:
			return RebootRequired, nil
		}
		return "", j.failed(code, fmt.Sprintf("winget reported 0x%08X. See its output above.", hresult))
	}
	switch {
	case code == exitRebootRequired:
		return RebootRequired, nil
	case code == exitElevationCancelled && j.plan.Elevates():
		return "", ErrElevationCancelled.With("tool", name)
	}
	hint := "See the output above."
	if j.plan.Elevates() {
		hint = "To see the installer's messages, run this again from an administrator terminal."
	}
	if j.plan.Tool.failHint != "" {
		hint += "\n" + j.plan.Tool.failHint
	}
	return "", j.failed(code, hint)
}

// failed builds the error for a non-zero installer exit, which vgo passes on as
// its own exit status.
func (j Job) failed(code int, hint string) error {
	err := ErrInstallerFailed.With("tool", j.plan.Tool.Name).With("code", code).With("hint", hint)
	err.Exit = code
	return err
}

// featureScript runs a cmdlet and turns its result into an exit code.
func featureScript(cmdlet string) string {
	return `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
try {
    $result = ` + cmdlet + `
    $result | Out-String | Write-Host
    if ($result.RestartNeeded) { exit 3010 }
    exit 0
} catch {
    [Console]::Error.WriteLine($_.Exception.Message)
    exit 1
}
`
}

// elevateScript runs script in an administrator PowerShell and exits with its
// exit code. Start-Process reports a refused prompt only as a localised message,
// so it is compared with Windows' own text for ERROR_CANCELLED.
func elevateScript(script string) string {
	return `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
try {
    $child = Start-Process -FilePath (Join-Path $PSHOME 'powershell.exe') -ArgumentList '-NoProfile', '-NonInteractive', '-EncodedCommand', '` + encodeCommand(script) + `' -Verb RunAs -Wait -PassThru
} catch {
    [Console]::Error.WriteLine($_.Exception.Message)
    if ($_.Exception.Message.Contains((New-Object ComponentModel.Win32Exception 1223).Message)) { exit 1223 }
    exit 1
}
if ($null -eq $child.ExitCode) { exit 1 }
exit $child.ExitCode
`
}

func powerShellArgs(script string) []string {
	return []string{"-NoProfile", "-NonInteractive", "-EncodedCommand", encodeCommand(script)}
}

// encodeCommand encodes a script as -EncodedCommand expects: base64 of UTF-16LE.
func encodeCommand(script string) string {
	units := utf16.Encode([]rune(script))
	b := make([]byte, 0, 2*len(units))
	for _, u := range units {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	return base64.StdEncoding.EncodeToString(b)
}

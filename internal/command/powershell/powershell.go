// Package powershell implements "vgo powershell". PowerShell remoting is not
// spoken by vgo: it starts the PowerShell of this computer.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package powershell

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/communicator/winrm"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
)

const usage = "Usage: vgo powershell [options] [name|id] [-- extra powershell args]\n\n" +
	"Opens a PowerShell session of this computer to a Windows machine, or runs\n" +
	"one command in it."

// passwordVariable carries the password to the PowerShell vgo starts, which
// takes it out of its environment at once: a command line can be read by others.
const passwordVariable = "VGO_WINRM_PASSWORD" // #nosec G101 -- the name of a variable

var (
	errElevatedNoCommand = apperr.New("powershell_elevated_no_command",
		"The elevated option of \"vgo powershell\" needs a command: give one with --command.").
		WithClass("Vagrant::Errors::CLIInvalidUsage")
	errHostUnsupported = apperr.New(apperr.CodeUnsupported,
		"PowerShell remoting is started on Windows hosts only. Use \"vgo winrm -c\" to run\n"+
			"a command in the machine.")
	errNoPowerShell = apperr.New("powershell_not_found",
		"\"powershell\" was not found in the PATH.").
		WithClass("Vagrant::Errors::PowerShellNotFound")
	errNotReady = apperr.New("powershell_machine_not_ready",
		"The machine '%{name}' does not answer over WinRM.")
	errCommandFailed = apperr.New("powershell_command_failed",
		"The command ended with status %{status}.")
)

// Command returns "vgo powershell".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:     "powershell",
		Synopsis: "connects to machine via powershell remoting",
		Primary:  true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

// request is what the command line asked for.
type request struct {
	command  string
	elevated bool
	extra    []string // the arguments after "--"
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	var req request
	own := *inv
	if i := slices.Index(inv.Args, "--"); i >= 0 {
		own.Args, req.extra = inv.Args[:i], slices.Clone(inv.Args[i+1:])
	}
	fs := pflag.NewFlagSet("powershell", pflag.ContinueOnError)
	command := fs.StringP("command", "c", "", "Execute a PowerShell command directly")
	elevated := fs.BoolP("elevated", "e", false, "Execute the command with elevated permissions")
	names, done, err := own.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	req.command, req.elevated = *command, *elevated
	if req.elevated && req.command == "" {
		return 1, errElevatedNoCommand
	}
	sel, err := project.Select(ctx, inv, registry, names, core.TargetOptions{Single: true})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	// Single gives exactly one machine.
	return connect(ctx, inv, sel.Machines[0], req)
}

func connect(ctx context.Context, inv *cli.Invocation, m *core.Machine, req request) (code int, err error) {
	if !m.Config().UsesWinRM() {
		return 1, winrm.ErrInvalidCommunicator.With("name", m.Name())
	}
	if down := project.RequireRunning(ctx, m); down != nil {
		return 1, down //nolint:wrapcheck // already a message for the user
	}
	c, err := project.Connect(inv, m, nil)
	if err != nil {
		return 1, err //nolint:wrapcheck // already names the machine
	}
	defer func() {
		if closeErr := c.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close the connection to machine %q: %w", m.Name(), closeErr))
			code = 1
		}
	}()
	ready, err := c.Ready(ctx)
	if err != nil {
		return 1, err //nolint:wrapcheck // the communicator says what failed
	}
	if !ready {
		return 1, errNotReady.With("name", m.Name())
	}
	if req.command != "" {
		return execute(ctx, m, c, req)
	}
	return session(ctx, inv, m, req.extra)
}

// execute runs one command over WinRM.
func execute(ctx context.Context, m *core.Machine, c core.Communicator, req request) (int, error) {
	var stdout, stderr bytes.Buffer
	status, err := c.Execute(ctx, core.GuestCommand{
		Line: req.command, Sudo: req.elevated, Stdout: &stdout, Stderr: &stderr,
	})
	if err != nil {
		return 1, err //nolint:wrapcheck // the communicator says what failed
	}
	if out := strings.TrimRight(stdout.String(), "\r\n"); out != "" {
		m.UI().Detail(out)
	}
	if problem := strings.TrimRight(stderr.String(), "\r\n"); problem != "" {
		m.UI().Error(problem)
	}
	if status != 0 {
		return 1, errCommandFailed.With("status", status)
	}
	m.UI().Success(fmt.Sprintf("Command: %s executed successfully with output code %d.", req.command, status))
	return 0, nil
}

// session starts an interactive PowerShell whose prompt is the machine's.
func session(ctx context.Context, inv *cli.Invocation, m *core.Machine, extra []string) (int, error) {
	if inv.Platform.OS != "windows" {
		return 1, errHostUnsupported
	}
	path, err := inv.Runner.LookPath("powershell")
	if err != nil {
		return 1, errNoPowerShell.Wrap(err)
	}
	at, err := project.WinRMAddress(ctx, m)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	cfg := &m.Config().WinRM
	m.UI().Detail("Creating powershell session to " + at.String())
	m.UI().Detail("Username: " + cfg.Username.V)
	if cfg.Transport.V != config.TransportSSL {
		m.UI().Detail("If PowerShell refuses because the computer is not trusted, run this once as\n" +
			"administrator (vgo does not change the settings of this computer):\n" +
			"  Set-Item wsman:\\localhost\\Client\\TrustedHosts -Value " + winrm.Quote(at.Host) + " -Concatenate -Force")
	}

	args := []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-NoExit"}
	args = append(args, extra...)
	args = append(args, "-EncodedCommand", encode(script(cfg, at)))
	// The session gets Ctrl-C itself and must not be killed with the terminal in
	// an odd state.
	result, err := inv.Runner.Run(context.WithoutCancel(ctx), process.Command{
		Path: path, Args: args, Env: []string{passwordVariable + "=" + cfg.Password.V},
		Stdin: inv.Stdin, Stdout: inv.Stdout, Stderr: inv.Stderr,
	})
	if err != nil {
		return 1, fmt.Errorf("run PowerShell: %w", err)
	}
	return result.ExitCode, nil
}

// script is what the PowerShell of this computer runs.
func script(cfg *config.WinRM, at *winrm.Address) string {
	user := cfg.Username.V
	if !strings.ContainsAny(user, `\@`) {
		user = at.Host + `\` + user
	}
	enter := "Enter-PSSession -ComputerName " + winrm.Quote(at.Host) + " -Port " + strconv.Itoa(at.Port) +
		" -Credential $credential"
	if cfg.Transport.V == config.TransportSSL {
		enter += " -UseSSL"
		if !cfg.SSLPeerVerification.V {
			enter += " -SessionOption (New-PSSessionOption -SkipCACheck -SkipCNCheck)"
		}
	}
	return "$password = New-Object System.Security.SecureString\n" +
		"if ($env:" + passwordVariable + ") { $password = ConvertTo-SecureString -String $env:" + passwordVariable +
		" -AsPlainText -Force }\n" +
		"Remove-Item -LiteralPath Env:" + passwordVariable + " -ErrorAction SilentlyContinue\n" +
		"$credential = New-Object System.Management.Automation.PSCredential(" + winrm.Quote(user) + ", $password)\n" +
		// The window closes when the session of the machine ends.
		"function prompt { kill $PID }\n" +
		enter
}

// encode writes a script as -EncodedCommand takes it.
func encode(script string) string {
	units := utf16.Encode([]rune(script))
	data := make([]byte, 0, 2*len(units))
	for _, u := range units {
		data = binary.LittleEndian.AppendUint16(data, u)
	}
	return base64.StdEncoding.EncodeToString(data)
}

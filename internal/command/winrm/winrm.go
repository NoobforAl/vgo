// Package winrmcmd implements "vgo winrm" and "vgo winrm-config".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package winrmcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/communicator/winrm"
	"github.com/NoobforAl/vgo/internal/core"
)

const (
	usage       = "Usage: vgo winrm [options] [name|id]"
	configUsage = "Usage: vgo winrm-config [options] [name|id]"

	shellPowerShell = "powershell"
	shellCmd        = "cmd"
)

var (
	errUsage = apperr.New(apperr.CodeInvalidOptions, "%{reason}\n\n"+usage).
			WithClass("Vagrant::Errors::CLIInvalidUsage")
	errControlCharacter = apperr.New("winrm_config_control_character",
		"A value of the WinRM configuration holds a line break or another control\n"+
			"character, which would add lines to the output: %{value}")
)

// Command returns "vgo winrm".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:     "winrm",
		Synopsis: "executes commands on a machine via WinRM",
		Primary:  true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("winrm", pflag.ContinueOnError)
	commands := fs.StringArrayP("command", "c", nil, "Execute a WinRM command directly (may be given several times)")
	elevated := fs.BoolP("elevated", "e", false, "Run with elevated credentials")
	shell := fs.StringP("shell", "s", shellPowerShell, "Use the given shell (powershell, cmd)")
	names, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	switch {
	case *shell != shellPowerShell && *shell != shellCmd:
		return 1, errUsage.With("reason", "--shell takes powershell or cmd.")
	case *shell == shellCmd && *elevated:
		return 1, errUsage.With("reason", "--elevated runs PowerShell; leave --shell cmd out.")
	}

	sel, err := project.Select(ctx, inv, registry, names, core.TargetOptions{Single: true})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	// Single gives exactly one machine.
	return execute(ctx, inv, sel.Machines[0], *commands, *shell, *elevated)
}

// cmdRunner is a communicator that has the cmd shell too.
type cmdRunner interface {
	Cmd(ctx context.Context, line string, stdout, stderr io.Writer) (int, error)
}

func execute(ctx context.Context, inv *cli.Invocation, m *core.Machine,
	commands []string, shell string, elevated bool,
) (code int, err error) {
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
	for _, line := range commands {
		var status int
		cmd, ok := c.(cmdRunner)
		if shell == shellCmd && ok {
			status, err = cmd.Cmd(ctx, line, inv.Stdout, inv.Stderr)
		} else {
			status, err = c.Execute(ctx, core.GuestCommand{
				Line: line, Sudo: elevated, Stdout: inv.Stdout, Stderr: inv.Stderr,
			})
		}
		if err != nil {
			return 1, err //nolint:wrapcheck // the communicator says what failed
		}
		// As in Vagrant, the first command that fails ends the run.
		if status != 0 {
			return 1, nil
		}
	}
	return 0, nil
}

// ConfigCommand returns "vgo winrm-config".
func ConfigCommand(registry core.Registry) cli.Command {
	return cli.Command{
		Name:     "winrm-config",
		Synopsis: "outputs WinRM configuration",
		Primary:  true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return config(ctx, inv, registry)
		},
	}
}

func config(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("winrm-config", pflag.ContinueOnError)
	host := fs.String("host", "", "Name the host for the config")
	names, done, err := inv.Parse(fs, configUsage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	sel, err := project.Select(ctx, inv, registry, names, core.TargetOptions{})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	for _, m := range sel.Machines {
		text, err := render(ctx, inv, m, *host)
		if err != nil {
			return 1, err
		}
		m.UI().Machine("winrm-config", text)
		// Written as it is, without colour or a prefix, with secrets masked.
		shown := inv.Scrubber.Scrub(text)
		if _, err := io.WriteString(inv.Stdout, shown+"\n"); err != nil {
			return 1, fmt.Errorf("write the WinRM configuration: %w", err)
		}
		if shown != text {
			m.UI().Warn("Values that vgo treats as secret are shown as *****; the password is that\n" +
				"of config.winrm.password.")
		}
	}
	return 0, nil
}

// render writes one "Host" section, as Vagrant's template does.
func render(ctx context.Context, inv *cli.Invocation, m *core.Machine, host string) (string, error) {
	if !m.Config().UsesWinRM() {
		return "", winrm.ErrInvalidCommunicator.With("name", m.Name())
	}
	if err := project.RequireRunning(ctx, m); err != nil {
		return "", err //nolint:wrapcheck // already a message for the user
	}
	at, err := project.WinRMAddress(ctx, m)
	if err != nil {
		return "", err //nolint:wrapcheck // already a message for the user
	}
	rdp, err := project.RDPInfo(ctx, inv, m)
	if err != nil {
		return "", err //nolint:wrapcheck // already a message for the user
	}
	if host == "" {
		host = m.Name()
	}
	cfg := &m.Config().WinRM

	var b strings.Builder
	var bad string
	line := func(indent, key, value string) {
		if strings.ContainsFunc(value, unicode.IsControl) {
			bad = key
		}
		b.WriteString(indent + key + " " + value + "\n")
	}
	line("", "Host", host)
	line("  ", "HostName", at.Host)
	line("  ", "User", cfg.Username.V)
	line("  ", "Password", cfg.Password.V)
	line("  ", "Port", strconv.Itoa(at.Port))
	if rdp.Port != 0 {
		line("  ", "RDPHostName", rdp.Host)
		line("  ", "RDPPort", strconv.Itoa(rdp.Port))
		line("  ", "RDPUser", rdp.Username)
		line("  ", "RDPPassword", rdp.Password)
	}
	if bad != "" {
		return "", errControlCharacter.With("value", bad)
	}
	return b.String(), nil
}

// Package sshcmd implements "vgo ssh". It runs the ssh program of the system, as
// Vagrant does.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package sshcmd

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
)

const usage = "Usage: vgo ssh [options] [name|id] [-- extra ssh args]"

const passwordWarning = "Warning: the password of config.ssh is not given to ssh, and no private\n" +
	"key is configured. ssh will ask for what it needs."

var (
	errNotCreated = apperr.New("vm_not_created",
		"VM must be created before running this command. Run `vgo up` first.").
		WithClass("Vagrant::Errors::VMNotCreatedError")
	errNotRunning = apperr.New("vm_not_running",
		"VM must be running to open SSH connection. Run `vgo up`\n"+
			"to start the virtual machine.").
		WithClass("Vagrant::Errors::VMNotRunningError")
	errRequiresKeys = apperr.New("ssh_run_requires_keys",
		"Using `vgo ssh -c` requires key-based SSH authentication, but your\n"+
			"environment is configured to use only password-based authentication.\n"+
			"Please configure your Vagrantfile with a private key to use this\n"+
			"feature.\n\n"+
			"Note that vgo can automatically insert a keypair and use that\n"+
			"keypair for you. Just set `config.ssh.insert_key = true` in your\n"+
			"Vagrantfile.").
		WithClass("Vagrant::Errors::SSHRunRequiresKeys")
	errUnavailable = apperr.New("ssh_unavailable",
		"`ssh` binary could not be found. Is an SSH client installed?").
		WithClass("Vagrant::Errors::SSHUnavailable")
	errUnavailableWindows = apperr.New("ssh_unavailable",
		"`ssh` executable not found in any directories in the %PATH% variable. Is an\n"+
			"SSH client installed? Try installing the OpenSSH client of Windows or Git,\n"+
			"which contains one. Or use your favorite SSH client with the following\n"+
			"authentication information shown below:\n\n"+
			"Host: %{host}\nPort: %{port}\nUsername: %{username}\nPrivate key: %{key_path}").
		WithClass("Vagrant::Errors::SSHUnavailableWindows")
	errPutty = apperr.New("ssh_is_putty_link",
		"The `ssh` executable found in the PATH is a PuTTY Link SSH client.\n"+
			"vgo is only compatible with OpenSSH SSH clients. Please install an\n"+
			"OpenSSH SSH client or manually SSH in using your existing client using\n"+
			"the information below.\n\n"+
			"Host: %{host}\nPort: %{port}\nUsername: %{username}\nPrivate key: %{key_path}").
		WithClass("Vagrant::Errors::SSHIsPuttyLink")
)

// Command returns "vgo ssh".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:     "ssh",
		Synopsis: "connects to machine via SSH",
		Primary:  true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

// request is what the command line asked for.
type request struct {
	command    string
	hasCommand bool
	plain, tty bool
	extra      []string // the arguments after "--"
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	var req request
	// What follows "--" is for ssh and is not parsed here.
	own := *inv
	if i := slices.Index(inv.Args, "--"); i >= 0 {
		own.Args, req.extra = inv.Args[:i], slices.Clone(inv.Args[i+1:])
	}
	fs := pflag.NewFlagSet("ssh", pflag.ContinueOnError)
	command := fs.StringP("command", "c", "", "Execute an SSH command directly")
	plain := fs.BoolP("plain", "p", false, "Plain mode, leaves authentication up to user")
	// "--no-tty" is a global option, so "--tty=false" is how to turn it off.
	tty := fs.BoolP("tty", "t", true, "Enables tty when executing an ssh command (--tty=false turns it off)")
	names, done, err := own.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	req.command, req.hasCommand, req.plain, req.tty = *command, fs.Changed("command"), *plain, *tty

	p, err := project.Open(inv, registry)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	machines, err := p.Targets(ctx, names, core.TargetOptions{Single: true})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	// Single gives exactly one machine.
	return connect(ctx, inv, machines[0], req)
}

func connect(ctx context.Context, inv *cli.Invocation, m *core.Machine, req request) (int, error) {
	st, err := m.State(ctx)
	switch {
	case err != nil:
		return 1, err //nolint:wrapcheck // already names the machine
	case st.ID == core.StateNotCreated:
		return 1, errNotCreated
	case st.ID != project.Running:
		return 1, errNotRunning
	}
	info, err := project.SSHInfo(ctx, inv.Platform, m)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	s := &m.Config().SSH
	if len(info.PrivateKeyPaths) == 0 {
		if req.hasCommand && s.KeysOnly.V {
			return 1, errRequiresKeys
		}
		if s.Password.V != "" {
			m.UI().Warn(passwordWarning)
		}
	}

	path, err := findSSH(ctx, inv, info)
	if err != nil {
		return 1, err
	}
	if s.SSHCommand.V != "" {
		path = s.SSHCommand.V
	}

	// An interactive session is left to ssh, which gets Ctrl-C itself and must
	// not be killed with the terminal in raw mode.
	runCtx := context.WithoutCancel(ctx)
	extra := slices.Clone(req.extra)
	if req.hasCommand {
		runCtx = ctx
		if req.tty && !slices.Contains(extra, "-t") && !slices.Contains(extra, "-T") {
			extra = append(extra, "-t")
		}
		extra = append(extra, remoteCommand(s.Shell.V, req.command))
	}
	result, err := inv.Runner.Run(runCtx, process.Command{
		Path: path, Args: arguments(info, s, req.plain, extra),
		Stdin: inv.Stdin, Stdout: inv.Stdout, Stderr: inv.Stderr,
	})
	if err != nil {
		return 1, fmt.Errorf("run ssh: %w", err)
	}
	return result.ExitCode, nil
}

func findSSH(ctx context.Context, inv *cli.Invocation, info *core.SSHInfo) (string, error) {
	details := func(e *apperr.Error) error {
		return e.With("host", info.Host).With("port", info.Port).With("username", info.Username).
			With("key_path", strings.Join(info.PrivateKeyPaths, ", "))
	}
	path, err := inv.Runner.LookPath("ssh")
	if err != nil {
		if inv.Platform.OS == "windows" {
			return "", details(errUnavailableWindows)
		}
		return "", errUnavailable
	}
	if inv.Platform.OS == "windows" {
		result, err := inv.Runner.Run(ctx, process.Command{Path: path})
		if err != nil {
			return "", fmt.Errorf("check the ssh program: %w", err)
		}
		out := string(result.Stdout)
		if strings.Contains(out, "PuTTY Link") || strings.Contains(out, "Plink: command-line connection utility") {
			return "", details(errPutty)
		}
	}
	return path, nil
}

// arguments builds the command line of ssh as Vagrant does.
func arguments(info *core.SSHInfo, s *config.SSH, plain bool, extra []string) []string {
	host := info.Host
	if !plain {
		host = info.Username + "@" + host
	}
	args := []string{host, "-p", strconv.Itoa(info.Port), "-o", "LogLevel=FATAL"}
	add := func(options ...string) {
		for _, o := range options {
			args = append(args, "-o", o)
		}
	}
	if s.Compression.V {
		add("Compression=yes")
	}
	if s.DSAAuthentication.V {
		add("DSAAuthentication=yes")
	}
	if !plain && s.KeysOnly.V {
		add("IdentitiesOnly=yes")
	}
	if v := s.VerifyHostKey.V; v == "" || v == "never" {
		add("StrictHostKeyChecking=no", "UserKnownHostsFile=/dev/null")
	}
	if !s.DisableDeprecatedAlgorithms.V {
		add("PubkeyAcceptedKeyTypes=+ssh-rsa", "HostKeyAlgorithms=+ssh-rsa")
	}
	if !plain {
		for _, path := range info.PrivateKeyPaths {
			// "-i" would have ssh expand a "%" in the path.
			if strings.Contains(path, "%") {
				add(`IdentityFile="` + strings.ReplaceAll(path, "%", "%%") + `"`)
				continue
			}
			args = append(args, "-i", path)
		}
	}
	if s.ForwardX11.V {
		add("ForwardX11=yes", "ForwardX11Trusted=yes")
	}
	if s.Config.V != "" {
		args = append(args, "-F", s.Config.V)
	}
	if s.ProxyCommand.V != "" {
		add("ProxyCommand=" + s.ProxyCommand.V)
	}
	if len(s.ForwardEnv.V) > 0 {
		add("SendEnv=" + strings.Join(s.ForwardEnv.V, " "))
	}
	if s.ForwardAgent.V {
		add("ForwardAgent=yes")
	}
	args = append(args, s.ExtraArgs.V...)
	return append(args, extra...)
}

// remoteCommand wraps the command of "-c" in the shell of config.ssh.shell.
func remoteCommand(shell, command string) string {
	switch shell {
	case "cmd":
		return "cmd /C " + command
	case "powershell":
		units := utf16.Encode([]rune(`$ProgressPreference = "SilentlyContinue"; ` + command))
		data := make([]byte, 0, 2*len(units))
		for _, u := range units {
			data = binary.LittleEndian.AppendUint16(data, u)
		}
		return "powershell -encodedCommand " + base64.StdEncoding.EncodeToString(data)
	default:
		return shell + " -c '" + strings.ReplaceAll(command, "'", `'\''`) + "'"
	}
}

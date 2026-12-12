// Package sshconfig implements "vgo ssh-config".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package sshconfig

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

const usage = "Usage: vgo ssh-config [options] [name|id]"

var errControlCharacter = apperr.New("ssh_config_control_character",
	"A value of the SSH configuration holds a line break or another control\n"+
		"character, which would add lines to the output: %{value}")

// Command returns "vgo ssh-config".
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:     "ssh-config",
		Synopsis: "outputs OpenSSH valid configuration to connect to the machine",
		Primary:  true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("ssh-config", pflag.ContinueOnError)
	host := fs.String("host", "", "Name the host for the config")
	names, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	p, err := project.Open(inv, registry)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	machines, err := p.Targets(ctx, names, core.TargetOptions{})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	for _, m := range machines {
		info, err := project.SSHInfo(ctx, inv.Platform, m)
		if err != nil {
			return 1, err //nolint:wrapcheck // already a message for the user
		}
		name := *host
		if name == "" {
			name = m.Name()
		}
		text, err := render(inv.Platform.OS, name, info, &m.Config().SSH)
		if err != nil {
			return 1, err
		}
		m.UI().Machine("ssh-config", text)
		// The text is for other programs, so it is written as it is, without
		// colour or a prefix. The blank line separates the machines.
		if _, err := io.WriteString(inv.Stdout, inv.Scrubber.Scrub(text)+"\n"); err != nil {
			return 1, fmt.Errorf("write the SSH configuration: %w", err)
		}
	}
	return 0, nil
}

// render writes one "Host" section, as Vagrant's template does.
func render(goos, host string, info *core.SSHInfo, s *config.SSH) (string, error) {
	var b strings.Builder
	var bad string
	line := func(indent, key, value string) {
		if strings.ContainsFunc(value, unicode.IsControl) {
			bad = value
		}
		b.WriteString(indent + key + " " + value + "\n")
	}
	option := func(key, value string) { line("  ", key, value) }

	line("", "Host", host)
	if v := s.Config.V; v != "" {
		option("Include", quote(v))
	}
	option("HostName", info.Host)
	option("User", info.Username)
	option("Port", strconv.Itoa(info.Port))
	if v := s.VerifyHostKey.V; v == "" || v == "never" {
		option("UserKnownHostsFile", "/dev/null")
		option("StrictHostKeyChecking", "no")
	}
	option("PasswordAuthentication", "no")
	for _, path := range info.PrivateKeyPaths {
		if goos == "windows" {
			path = strings.ReplaceAll(path, `\`, "/")
		}
		// OpenSSH expands "%" tokens in this setting.
		option("IdentityFile", quote(strings.ReplaceAll(path, "%", "%%")))
	}
	if s.KeysOnly.V {
		option("IdentitiesOnly", "yes")
	}
	option("LogLevel", "FATAL")
	if s.ForwardAgent.V {
		option("ForwardAgent", "yes")
	}
	if s.ForwardX11.V {
		option("ForwardX11", "yes")
	}
	if v := s.ProxyCommand.V; v != "" {
		option("ProxyCommand", v)
	}
	if !s.DisableDeprecatedAlgorithms.V {
		option("PubkeyAcceptedKeyTypes", "+ssh-rsa")
		option("HostKeyAlgorithms", "+ssh-rsa")
	}
	if bad != "" {
		return "", errControlCharacter.With("value", strconv.Quote(bad))
	}
	return b.String(), nil
}

// quote wraps a path that holds a space.
func quote(path string) string {
	if strings.Contains(path, " ") {
		return `"` + path + `"`
	}
	return path
}

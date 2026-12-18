// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package project

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
)

// Errors about reaching a machine.
var (
	ErrSSHNotReady = apperr.New("ssh_not_ready",
		"The provider for this Vagrant-managed machine is reporting that it\n"+
			"is not yet ready for SSH. Depending on your provider this can carry\n"+
			"different meanings. Make sure your machine is created and running and\n"+
			"try again. Additionally, check the output of `vgo status` to verify\n"+
			"that the machine is in the state that you expect. If you continue to\n"+
			"get this error message, please view the documentation for the provider\n"+
			"you're using.").
		WithClass("Vagrant::Errors::SSHNotReady")

	ErrSSHKeyPermissions = apperr.New("ssh_key_bad_permissions",
		"The private key to connect to this machine via SSH has invalid permissions\n"+
			"set on it. The permissions of the private key should be set to 0600, otherwise\n"+
			"SSH will ignore the key. vgo tried to do this automatically for you but\n"+
			"failed. Please set the permissions on the following file to 0600 and then\n"+
			"try running this command again:\n\n%{key_path}").
		WithClass("Vagrant::Errors::SSHKeyBadPermissions")

	ErrCommunicatorUnsupported = apperr.New(apperr.CodeUnsupported,
		"The machine '%{name}' uses the '%{communicator}' communicator, so there is\n"+
			"no SSH to it. A \"winrm\" machine is reached with \"vgo winrm\", \"vgo powershell\"\n"+
			"or \"vgo rdp\".")
)

// SSHInfo says how to reach a machine: what the provider says, with the settings
// of the machine applied as Vagrant applies them.
func SSHInfo(ctx context.Context, p platform.Platform, m *core.Machine) (*core.SSHInfo, error) {
	cfg := m.Config()
	if c := cfg.VM.Communicator.V; c != "" && c != "ssh" {
		return nil, ErrCommunicatorUnsupported.With("name", m.Name()).With("communicator", c)
	}
	provided, err := m.Provider().SSHInfo(ctx)
	if err != nil {
		return nil, fmt.Errorf("find how to reach machine %q: %w", m.Name(), err)
	}
	if provided == nil {
		return nil, ErrSSHNotReady
	}
	info := *provided
	override(&info, &cfg.SSH)
	if info.Host == "" || info.Port == 0 {
		return nil, ErrSSHNotReady
	}

	paths := make([]string, 0, len(info.PrivateKeyPaths))
	for _, path := range info.PrivateKeyPaths {
		path = expand(p, m.ProjectDir(), path)
		if err := protect(p.OS, path); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	info.PrivateKeyPaths = paths
	return &info, nil
}

// override applies config.ssh to what the provider says, and config.ssh.default
// to what both leave open.
func override(info *core.SSHInfo, s *config.SSH) {
	if v, ok := s.Host.Get(); ok {
		info.Host = v
	}
	if v, ok := s.Port.Get(); ok {
		info.Port = v
	}
	if v, ok := s.Username.Get(); ok {
		info.Username = v
	}
	if info.Host == "" {
		info.Host = s.Default.Host.V
	}
	if info.Port == 0 {
		info.Port = s.Default.Port.V
	}
	if info.Username == "" {
		info.Username = s.Default.Username.V
	}
	if len(info.PrivateKeyPaths) == 0 && s.Password.V == "" {
		keys := s.PrivateKeyPath.V
		if len(keys) == 0 {
			keys = s.Default.PrivateKeyPath.V
		}
		info.PrivateKeyPaths = slices.Clone(keys)
	}
}

// expand makes a path of the configuration absolute.
func expand(p platform.Platform, root, path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := p.UserHomeDir()
		if err == nil && home != "" {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	switch {
	case filepath.IsAbs(path):
		return path
	case strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`):
		return filepath.VolumeName(root) + path
	default:
		return filepath.Join(root, path)
	}
}

// protect makes a key readable by its owner only, which ssh insists on. Windows
// has no such mode bits; ssh checks the access list there and says so itself.
func protect(goos, path string) error {
	if goos == "windows" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		// ssh reports a key it cannot read.
		return nil //nolint:nilerr // not a permission problem
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() == 0o600 {
		return nil
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return ErrSSHKeyPermissions.With("key_path", path).Wrap(err)
	}
	return nil
}

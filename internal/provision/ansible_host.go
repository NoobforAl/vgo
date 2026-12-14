// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
)

const (
	windows = "windows"
	// The inventory, below the data of the machine.
	inventoryDirectory = "ansible-inventory"
	inventoryFile      = "vagrant_ansible_inventory"
)

// hostAnsible is one run of the "ansible" provisioner, which runs on this
// computer. No shell is involved: every argument reaches the program as written.
type hostAnsible struct {
	s    provisioning
	m    core.MachineContext
	p    *config.Provisioner
	root string
}

func (h hostAnsible) fail(reason string) *apperr.Error {
	return ErrInvalid.With("provisioner", label(h.p)).With("reason", reason)
}

func (h hostAnsible) missing(program, advice string) error {
	return ErrAnsibleMissing.With("provisioner", label(h.p)).With("program", program).
		With("where", "on this computer").With("advice", advice)
}

// file makes a path of the configuration absolute and checks that it is there.
func (h hostAnsible) file(setting, name string, directory bool) (string, error) {
	at, err := h.s.hostPath(h.root, name)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(at)
	if errors.Is(err, fs.ErrNotExist) || err == nil && info.IsDir() && !directory {
		return "", ErrAnsibleFile.With("provisioner", label(h.p)).With("setting", setting).
			With("path", at).With("where", "on this computer")
	}
	if err != nil {
		return "", h.fail(setting + " cannot be read").Wrap(err)
	}
	return at, nil
}

// program finds the program that a setting names.
func (h hostAnsible) program(name string) (string, error) {
	if h.s.Runner == nil {
		return "", h.fail("vgo was built without a way to run programs")
	}
	wanted := name
	if strings.ContainsAny(name, `/\`) {
		var err error
		if wanted, err = h.s.hostPath(h.root, name); err != nil {
			return "", err
		}
	}
	found, err := h.s.Runner.LookPath(wanted)
	if err != nil {
		advice := "Install Ansible, or use the ansible_local provisioner, which runs it in the machine."
		if h.s.Platform.OS == windows {
			advice = "Ansible does not run on Windows; use the ansible_local provisioner, which runs it in the machine."
		}
		return "", h.missing(name, advice)
	}
	// cmd.exe reads the arguments of a batch file as commands.
	switch strings.ToLower(filepath.Ext(found)) {
	case ".bat", ".cmd":
		if h.s.Platform.OS == windows {
			return "", h.fail(found + " is a batch file, which vgo does not give arguments to: " +
				"cmd.exe would run what is in them")
		}
	}
	return found, nil
}

// run runs a program in the project directory and shows what it prints.
func (h hostAnsible) run(ctx context.Context, name string, command process.Command) error {
	var mu sync.Mutex
	stdout := &lineWriter{mu: &mu, say: h.m.UI().Detail}
	stderr := &lineWriter{mu: &mu, say: h.m.UI().Detail}
	command.Dir, command.Stdout, command.Stderr = h.root, stdout, stderr
	h.m.UI().Detail("Running " + name + "...")
	if h.p.Ansible.Verbose.V > 0 {
		h.m.UI().Detail(strings.Join(append(append(append([]string{}, command.Env...), command.Path), command.Args...), " "))
	}
	result, err := h.s.Runner.Run(ctx, command)
	stdout.flush()
	stderr.flush()
	if err != nil {
		return ErrHostCommand.With("provisioner", label(h.p)).With("what", name).With("reason", err.Error()).Wrap(err)
	}
	if result.ExitCode != 0 {
		return ErrHostCommand.With("provisioner", label(h.p)).With("what", name).
			With("reason", "it ended with status "+strconv.Itoa(result.ExitCode))
	}
	return nil
}

// checkVersion compares version with the "ansible" package of python3, as
// Vagrant does.
func (h hostAnsible) checkVersion(ctx context.Context) error {
	wanted := h.p.Ansible.Version.V
	if wanted == "" || wanted == "latest" {
		return nil
	}
	unknown := func() error {
		return h.fail("version is set, and the installed version of Ansible cannot be read with python3")
	}
	python, err := h.s.Runner.LookPath("python3")
	if err != nil {
		return unknown()
	}
	result, err := h.s.Runner.Run(ctx, process.Command{Path: python, Args: []string{"-c", ansibleVersion}, Dir: h.root})
	if err != nil {
		return fmt.Errorf("read the version of Ansible: %w", err)
	}
	current := strings.TrimSpace(string(result.Stdout))
	if result.ExitCode != 0 || current == "" {
		return unknown()
	}
	if current != wanted {
		return ErrAnsibleVersion.With("provisioner", label(h.p)).With("where", "on this computer").
			With("required", wanted).With("current", current)
	}
	return nil
}

// sshWord is one word of ANSIBLE_SSH_ARGS, which Ansible splits like a shell.
func sshWord(option, value string) string {
	if !strings.ContainsAny(value, " \t'\"\\") {
		return option + "=" + value
	}
	// ssh takes a value with spaces in double quotes.
	return quote(option + `="` + value + `"`)
}

// sshArguments is ANSIBLE_SSH_ARGS, built as Vagrant builds it.
func sshArguments(cfg *config.SSH, a *config.Ansible, info *core.SSHInfo) string {
	var options []string
	if command := cfg.ProxyCommand.V; command != "" {
		options = append(options, "-o "+quote("ProxyCommand="+command))
	}
	if !a.HostKeyChecking.V {
		options = append(options, "-o UserKnownHostsFile=/dev/null")
	}
	if cfg.KeysOnly.V {
		options = append(options, "-o IdentitiesOnly=yes")
	}
	// The generated inventory already names a single key.
	if _, own := a.InventoryPath.Get(); own || len(info.PrivateKeyPaths) != 1 {
		for _, key := range info.PrivateKeyPaths {
			options = append(options, "-o "+sshWord("IdentityFile", strings.ReplaceAll(key, "%", "%%")))
		}
	}
	if cfg.ForwardAgent.V {
		options = append(options, "-o ForwardAgent=yes")
	}
	options = append(options, a.RawSSHArgs.V...)
	if len(options) > 0 {
		options = append(options, "-o ControlMaster=auto", "-o ControlPersist=60s")
	}
	return strings.Join(options, " ")
}

// inventory writes the inventory of the running machines and returns its
// directory.
func (h hostAnsible) inventory(peers []core.PeerSSH) (string, error) {
	a := h.p.Ansible
	vars := hostLines(a)
	var text strings.Builder
	text.WriteString("# Generated by vgo\n\n")
	var names []string
	for _, peer := range peers {
		if peer.Info == nil || peer.Err != nil {
			why := "it does not run"
			if peer.Err != nil {
				why = strings.Join(strings.Fields(peer.Err.Error()), " ")
				h.m.UI().Warn(fmt.Sprintf("The machine %q is left out of the inventory: %s", peer.Name, why))
			}
			fmt.Fprintf(&text, "# MISSING: %q cannot be reached: %s\n", peer.Name, why)
			continue
		}
		info := peer.Info
		user, key := "", ""
		if a.ForceRemoteUser.V {
			user = "ansible_user=" + quote(info.Username)
		}
		if len(info.PrivateKeyPaths) > 0 {
			key = "ansible_ssh_private_key_file=" + quote(info.PrivateKeyPaths[0])
		}
		text.WriteString(hostLine(peer.Name, "ansible_host="+iniWord(info.Host), "ansible_port="+strconv.Itoa(info.Port),
			user, key, vars[peer.Name]))
		names = append(names, peer.Name)
	}
	text.WriteString(inventoryGroups(a, names, h.m.UI().Warn))

	dir := filepath.Join(h.m.Data().Dir(), inventoryDirectory)
	if err := writeInventory(dir, []byte(text.String())); err != nil {
		return "", fmt.Errorf("write the inventory: %w", err)
	}
	return dir, nil
}

// iniWord quotes a word of an inventory line, which Ansible splits like a
// shell, only when it needs it.
func iniWord(s string) string {
	if strings.ContainsAny(s, " \t'\"#\\") {
		return quote(s)
	}
	return s
}

// writeInventory replaces the inventory in one step. Ansible does not read the
// file it is written to, whose name starts with ".". It is not executable,
// which would make Ansible run it.
func writeInventory(dir string, content []byte) (err error) {
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, "."+inventoryFile+"-*")
	if err != nil {
		return fmt.Errorf("make a file in %s: %w", dir, err)
	}
	_, err = f.Write(content)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, inventoryFile))
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}

// checkHostAnsible refuses what is known before the machine is made: that
// ansible-playbook cannot be run on this computer.
func (s provisioning) checkHostAnsible(m core.MachineContext, p *config.Provisioner) error {
	h := hostAnsible{s: s, m: m, p: p, root: m.ProjectDir()}
	_, err := h.program(p.Ansible.PlaybookCommand.V)
	return err
}

// ansible runs ansible-playbook on this computer against the machines of the
// project.
func (s provisioning) ansible(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) error {
	h := hostAnsible{s: s, m: t.Machine, p: p, root: t.Machine.ProjectDir()}
	a := p.Ansible
	machines, err := projectOf(t.Machine, p)
	if err != nil {
		return err
	}
	if s.Platform.OS == windows {
		t.Machine.UI().Warn("Windows is not officially supported as the control machine of Ansible.")
	}

	playbook, err := h.program(a.PlaybookCommand.V)
	if err != nil {
		return err
	}
	// The files, which also become absolute.
	files := map[string]string{}
	for _, f := range []struct {
		setting   string
		v         config.Value[string]
		directory bool
	}{
		{"playbook", a.Playbook, false},
		{"inventory_path", a.InventoryPath, true},
		{"config_file", a.ConfigFile, false},
		{"galaxy_role_file", a.GalaxyRoleFile, false},
		{"vault_password_file", a.VaultPasswordFile, false},
		{"extra_vars", config.Value[string]{State: config.Set, V: a.ExtraVars.V.File}, false},
	} {
		if name, ok := f.v.Get(); ok && name != "" {
			if files[f.setting], err = h.file(f.setting, name, f.directory); err != nil {
				return err
			}
		}
	}
	if err = h.checkVersion(ctx); err != nil {
		return err
	}
	if file := files["vault_password_file"]; file != "" {
		content, readErr := os.ReadFile(file)
		if readErr != nil {
			return h.fail("vault_password_file cannot be read").Wrap(readErr)
		}
		s.scrubVaultPassword(string(content))
	}

	peers, err := machines.ProjectSSH(ctx)
	if err != nil {
		return fmt.Errorf("find how to reach the machines: %w", err)
	}
	var own *core.SSHInfo
	for _, peer := range peers {
		if peer.Name != t.Machine.Name() {
			continue
		}
		if peer.Err != nil {
			return fmt.Errorf("find how to reach the machine: %w", peer.Err)
		}
		own = peer.Info
	}
	if own == nil {
		return h.fail("the machine cannot be reached over SSH")
	}

	rolesPath, err := s.hostPath(h.root, a.GalaxyRolesPath.Or(filepath.Join(filepath.Dir(files["playbook"]), "roles")))
	if err != nil {
		return err
	}
	env := []string{"PYTHONUNBUFFERED=1", "ANSIBLE_NOCOLOR=true"}
	if _, ok := a.GalaxyRolesPath.Get(); ok {
		env = append(env, "ANSIBLE_ROLES_PATH="+rolesPath)
	}
	if file := files["config_file"]; file != "" {
		env = append(env, "ANSIBLE_CONFIG="+file)
	}
	if roleFile := files["galaxy_role_file"]; roleFile != "" {
		words := galaxyWords(a, roleFile, rolesPath)
		galaxy, findErr := h.program(words[0])
		if findErr != nil {
			return findErr
		}
		if err = h.run(ctx, "ansible-galaxy", process.Command{Path: galaxy, Args: words[1:], Env: env}); err != nil {
			return err
		}
	}

	inventory := files["inventory_path"]
	if inventory == "" {
		if inventory, err = h.inventory(peers); err != nil {
			return err
		}
	}

	cfg := &t.Machine.Config().SSH
	env = append(env, "ANSIBLE_HOST_KEY_CHECKING="+strconv.FormatBool(a.HostKeyChecking.V))
	if options := sshArguments(cfg, a, own); options != "" {
		env = append(env, "ANSIBLE_SSH_ARGS="+options)
	}

	args := []string{"--connection=ssh", "--timeout=30"}
	switch {
	case !a.ForceRemoteUser.V:
		args = append(args, "--user="+own.Username)
	case files["inventory_path"] != "":
		// An inventory of the user can only be overridden by a variable.
		args = append(args, "--extra-vars=ansible_user="+quote(own.Username))
	}
	if a.AskBecomePass.V {
		args = append(args, "--ask-become-pass")
	}
	if a.AskVaultPass.V {
		args = append(args, "--ask-vault-pass")
	}
	common, err := playbookArguments(t.Machine, a, inventory, func(name string) (string, error) {
		return s.hostPath(h.root, name)
	})
	if err != nil {
		return err
	}
	args = append(append(append(args, common...), a.RawArguments.V...), a.Playbook.V)
	command := process.Command{Path: playbook, Args: args, Env: env}
	if a.AskBecomePass.V || a.AskVaultPass.V {
		command.Stdin = os.Stdin
	}
	return h.run(ctx, "ansible-playbook", command)
}

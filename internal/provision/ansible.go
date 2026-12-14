// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

const (
	typeAnsible      = "ansible"
	typeAnsibleLocal = "ansible_local"
)

// ansibleVersion prints the version of the "ansible" package, as Vagrant asks.
const ansibleVersion = `import importlib.metadata; print(importlib.metadata.version('ansible'))`

// inventorySource is what an inventory needs to know of the other machines.
// *core.Machine is one.
type inventorySource interface {
	ProjectMachines() []string
	ProjectSSH(ctx context.Context) ([]core.PeerSSH, error)
}

var _ inventorySource = (*core.Machine)(nil)

func projectOf(m core.MachineContext, p *config.Provisioner) (inventorySource, error) {
	out, ok := m.(inventorySource)
	if !ok {
		return nil, ErrInvalid.With("provisioner", label(p)).With("reason", "the machines of the project are not known")
	}
	return out, nil
}

var rangePattern = regexp.MustCompile(`\[[a-z]:[a-z]\]|\[[0-9]+?:[0-9]+?\]`)

// hostLines returns the host_vars of each machine.
func hostLines(a *config.Ansible) map[string]string {
	out := map[string]string{}
	for _, h := range a.HostVars.V {
		out[h.Machine] = h.Line
	}
	return out
}

// inventoryGroups writes the groups of the configuration, with the members that
// are in the inventory, the way Vagrant does.
func inventoryGroups(a *config.Ansible, machines []string, warn func(string)) string {
	var out strings.Builder
	var defined []string
	var children, vars []config.AnsibleGroup
	patterns := false
	for _, g := range a.Groups.V {
		patterns = patterns || rangePattern.MatchString(g.Name) || slices.ContainsFunc(g.Members, rangePattern.MatchString)
		switch {
		case strings.HasSuffix(g.Name, ":children"):
			children = append(children, g)
			defined = append(defined, strings.TrimSuffix(g.Name, ":children"))
		case strings.HasSuffix(g.Name, ":vars"):
			vars = append(vars, g)
		default:
			defined = append(defined, g.Name)
			fmt.Fprintf(&out, "\n[%s]\n", g.Name)
			for _, member := range g.Members {
				if rangePattern.MatchString(member) || slices.Contains(machines, member) {
					out.WriteString(member + "\n")
				}
			}
		}
	}
	for _, g := range children {
		fmt.Fprintf(&out, "\n[%s]\n", g.Name)
		for _, member := range g.Members {
			if slices.Contains(defined, member) {
				out.WriteString(member + "\n")
			}
		}
	}
	for _, g := range vars {
		if g.Name == "all:vars" || slices.Contains(defined, strings.TrimSuffix(g.Name, ":vars")) {
			fmt.Fprintf(&out, "\n[%s]\n%s\n", g.Name, strings.Join(g.Members, "\n"))
		}
	}
	if patterns {
		warn("The inventory holds host patterns, which vgo does not check against the machines.")
	}
	return out.String()
}

// hostLine is one host of an inventory.
func hostLine(name string, settings ...string) string {
	words := []string{name}
	for _, s := range settings {
		if s != "" {
			words = append(words, s)
		}
	}
	return strings.Join(words, " ") + "\n"
}

// playbookArguments are the arguments of ansible-playbook that both
// provisioners give, before raw_arguments and the playbook. The file paths are
// those of the machine that runs Ansible.
func playbookArguments(
	m core.MachineContext, a *config.Ansible, inventory string, file func(string) (string, error),
) ([]string, error) {
	limit := m.Name()
	if v, ok := a.Limit.Get(); ok {
		limit = strings.Join(v, ",")
	}
	args := []string{"--limit=" + limit, "-i", inventory}
	if vars, ok := a.ExtraVars.Get(); ok {
		value := ""
		if vars.File != "" {
			name, err := file(vars.File)
			if err != nil {
				return nil, err
			}
			value = "@" + name
		} else {
			var out bytes.Buffer
			enc := json.NewEncoder(&out)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(vars.Vars); err != nil {
				return nil, fmt.Errorf("write extra_vars: %w", err)
			}
			value = strings.TrimSuffix(out.String(), "\n")
		}
		args = append(args, "--extra-vars="+value)
	}
	if a.Become.V {
		args = append(args, "--become")
	}
	if user := a.BecomeUser.V; user != "" {
		args = append(args, "--become-user="+user)
	}
	if n := a.Verbose.V; n > 0 {
		args = append(args, "-"+strings.Repeat("v", n))
	}
	if name, ok := a.VaultPasswordFile.Get(); ok {
		full, err := file(name)
		if err != nil {
			return nil, err
		}
		args = append(args, "--vault-password-file="+full)
	}
	if tags, ok := a.Tags.Get(); ok {
		args = append(args, "--tags="+strings.Join(tags, ","))
	}
	if tags, ok := a.SkipTags.Get(); ok {
		args = append(args, "--skip-tags="+strings.Join(tags, ","))
	}
	if task := a.StartAtTask.V; task != "" {
		args = append(args, "--start-at-task="+task)
	}
	return args, nil
}

// galaxyWords puts the role file and the roles directory into galaxy_command.
func galaxyWords(a *config.Ansible, roleFile, rolesPath string) []string {
	r := strings.NewReplacer("%{role_file}", roleFile, "%{roles_path}", rolesPath)
	out := make([]string, len(a.GalaxyCommand.V))
	for i, w := range a.GalaxyCommand.V {
		out[i] = r.Replace(w)
	}
	return out
}

// scrubVaultPassword keeps the password in a vault password file out of the
// output. A script that prints the password is not the password.
func (s provisioning) scrubVaultPassword(content string) {
	if s.Scrubber == nil || strings.HasPrefix(content, "#!") || len(content) > 4096 {
		return
	}
	first, _, _ := strings.Cut(content, "\n")
	s.Scrubber.Add(strings.TrimSpace(first))
}

// inGuest is the machine side of ansible_local. Paths are from
// provisioning_path, as in Vagrant.
func inGuest(a *config.Ansible, name string) string {
	if path.IsAbs(name) {
		return path.Clean(name)
	}
	return path.Join(a.ProvisioningPath.V, name)
}

// guestFiles checks in the machine that the named files are there.
func guestFiles(ctx context.Context, in inside, a *config.Ansible) error {
	check := func(setting, name, test string) error {
		at := inGuest(a, name)
		ok, err := in.test(ctx, "test "+test+" "+quote(at), false)
		if err != nil || ok {
			return err
		}
		return ErrAnsibleFile.With("provisioner", label(in.p)).With("setting", setting).
			With("path", at).With("where", "in the machine")
	}
	for _, f := range []struct {
		setting string
		v       config.Value[string]
		test    string
	}{
		{"playbook", a.Playbook, "-f"},
		{"inventory_path", a.InventoryPath, "-e"},
		{"config_file", a.ConfigFile, "-f"},
		{"galaxy_role_file", a.GalaxyRoleFile, "-f"},
		{"vault_password_file", a.VaultPasswordFile, "-f"},
	} {
		if name, ok := f.v.Get(); ok {
			if err := check(f.setting, name, f.test); err != nil {
				return err
			}
		}
	}
	if file := a.ExtraVars.V.File; file != "" {
		return check("extra_vars", file, "-f")
	}
	return nil
}

// ansibleLocal runs ansible-playbook in the machine, installing Ansible first
// when it is missing.
func (s provisioning) ansibleLocal(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) error {
	in, a := newInside(t, p), p.Ansible
	machines, err := projectOf(t.Machine, p)
	if err != nil {
		return err
	}
	if err = guestFiles(ctx, in, a); err != nil {
		return err
	}
	if err = checkAndInstallAnsible(ctx, in, a); err != nil {
		return err
	}
	if name, ok := a.VaultPasswordFile.Get(); ok {
		content, readErr := in.output(ctx, "read the vault password file", "cat -- "+quote(inGuest(a, name)), false)
		if readErr != nil {
			return readErr
		}
		s.scrubVaultPassword(content)
	}

	cd := "cd " + quote(a.ProvisioningPath.V) + " && "
	var configEnv []string
	if file, ok := a.ConfigFile.Get(); ok {
		configEnv = []string{"ANSIBLE_CONFIG=" + quote(file)}
	}
	rolesPath := inGuest(a, a.GalaxyRolesPath.Or(path.Join(path.Dir(inGuest(a, a.Playbook.V)), "roles")))
	if roleFile, ok := a.GalaxyRoleFile.Get(); ok {
		words := append(slices.Clone(configEnv), quoted(galaxyWords(a, inGuest(a, roleFile), rolesPath))...)
		if err = s.runInGuest(ctx, in, a, "ansible-galaxy", cd+strings.Join(words, " ")); err != nil {
			return err
		}
	}

	inventory, ok := a.InventoryPath.Get()
	if !ok {
		if inventory, err = shipInventory(ctx, in, a, machines.ProjectMachines()); err != nil {
			return err
		}
	}
	args, err := playbookArguments(t.Machine, a, inventory, func(name string) (string, error) { return name, nil })
	if err != nil {
		return err
	}
	args = append(append(args, a.RawArguments.V...), a.Playbook.V)

	env := []string{"PYTHONUNBUFFERED=1", "ANSIBLE_NOCOLOR=true"}
	if _, ok := a.GalaxyRolesPath.Get(); ok {
		env = append(env, "ANSIBLE_ROLES_PATH="+quote(rolesPath))
	}
	env = append(env, configEnv...)
	words := append(append(env, quote(a.PlaybookCommand.V)), quoted(args)...)
	return s.runInGuest(ctx, in, a, "ansible-playbook", cd+strings.Join(words, " "))
}

func (s provisioning) runInGuest(ctx context.Context, in inside, a *config.Ansible, name, line string) error {
	in.ui.Detail("Running " + name + "...")
	if a.Verbose.V > 0 {
		in.ui.Detail(line)
	}
	return in.execute(ctx, "run "+name, line, false)
}

// shipInventory writes the inventory of the machines into the machine and
// returns its directory.
func shipInventory(ctx context.Context, in inside, a *config.Ansible, names []string) (dir string, err error) {
	vars := hostLines(a)
	var inventory strings.Builder
	inventory.WriteString("# Generated by vgo\n\n")
	for _, name := range names {
		local := ""
		if name == in.t.Machine.Name() {
			local = "ansible_connection=local"
		}
		inventory.WriteString(hostLine(name, local, vars[name]))
	}
	inventory.WriteString(inventoryGroups(a, names, in.ui.Warn))

	tmp := path.Clean(a.TmpPath.V)
	dir = path.Join(tmp, "inventory")
	file := path.Join(dir, "vagrant_ansible_local_inventory")
	err = in.sudo(ctx, "make the directory of the inventory",
		"mkdir -p -- "+quote(dir),
		"chown -R -h "+quote(in.username())+" "+quote(tmp),
		"rm -f -- "+quote(file))
	if err != nil {
		return "", err
	}
	local, err := temporary([]byte(inventory.String()))
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.Remove(local)) }()
	if err = in.t.Communicator.Upload(ctx, local, file); err != nil {
		return "", err //nolint:wrapcheck // the communicator says what failed
	}
	return dir, nil
}

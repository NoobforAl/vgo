// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

const (
	typePuppetServer = "puppet_server"
	// puppetPackages is where the packages of Puppet put the program.
	puppetPackages = "/opt/puppetlabs/bin"
	puppetFacts    = "/etc/puppetlabs/facter/facts.d"
	// debianFacts is the only directory that the Facter of Debian reads.
	debianFacts = "/etc/facter/facts.d"
	factsFile   = "vagrant_facts.yaml"
	// puppetChanged is how Puppet ends when it changed something and all went
	// well.
	puppetChanged = 2
)

// puppetProgram finds puppet in the machine. As in Vagrant it is not installed.
func puppetProgram(ctx context.Context, in inside) (string, error) {
	candidates := []string{"puppet", path.Join(puppetPackages, "puppet")}
	if dir := in.p.Puppet.BinaryPath.V; dir != "" {
		candidates = []string{path.Join(dir, "puppet")}
	}
	for _, name := range candidates {
		there, err := in.test(ctx, "command -v "+quote(name)+" >/dev/null", true)
		if err != nil {
			return "", err
		}
		if there {
			return name, nil
		}
	}
	return "", ErrToolMissing.With("provisioner", label(in.p)).With("program", candidates[0]).
		With("advice", "vgo does not install Puppet, as Vagrant does not. Install it with a shell provisioner that "+
			"runs before this one: the package puppet-agent of Debian or Ubuntu, or OpenVox, the free build of the "+
			"same program (https://voxpupuli.org/openvox/install/).")
}

// facts writes facts as the environment variables that Facter reads.
func facts(all map[string]any) string {
	out := make([]config.EnvVar, 0, len(all))
	for _, name := range slices.Sorted(maps.Keys(all)) {
		value := ""
		if v := all[name]; v != nil {
			value = fmt.Sprint(v)
		}
		out = append(out, config.EnvVar{Name: "FACTER_" + name, Value: value})
	}
	return variables(out)
}

// puppetRun runs puppet and shows what it prints.
func puppetRun(ctx context.Context, in inside, what, line string) error {
	status, err := in.stream(ctx, line+noInput, true)
	if err != nil {
		return err
	}
	if status != 0 && status != puppetChanged {
		return ErrCommand.With("provisioner", label(in.p)).With("what", what).With("status", status)
	}
	return nil
}

var environmentManifest = regexp.MustCompile(`(?m)^\s*manifest\s*=\s*(\S+)`)

// puppetManifest is the manifest to apply: the one that is configured, or that
// of the environment.
func puppetManifest(ctx context.Context, in inside) (string, error) {
	c := in.p.Puppet
	if file, ok := c.ManifestFile.Get(); ok {
		return path.Join(c.ManifestsPath.V.Guest, file), nil
	}
	all := c.EnvironmentPath.V.Guest
	own := path.Join(all, c.Environment.V)
	conf, err := in.output(ctx, "read environment.conf", "cat -- "+quote(path.Join(own, "environment.conf"))+
		" 2>/dev/null || true", true)
	if err != nil {
		return "", err
	}
	found := environmentManifest.FindStringSubmatch(conf)
	if found == nil {
		return path.Join(own, "manifests"), nil
	}
	name := strings.NewReplacer("$codedir", path.Dir(all), "$environment", c.Environment.V).Replace(found[1])
	if !path.IsAbs(name) {
		name = path.Join(own, name)
	}
	return name, nil
}

// puppet runs "puppet apply".
func (s provisioning) puppet(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) error {
	in, c := newInside(t, p), p.Puppet
	folders := slices.Clone(c.ModulePath.V)
	if v, ok := c.EnvironmentPath.Get(); ok {
		folders = append(folders, v)
	}
	if v, ok := c.ManifestsPath.Get(); ok {
		folders = append(folders, v)
	}
	if err := in.sudo(ctx, "make temp_dir", "mkdir -p -- "+quote(c.TempDir.V)); err != nil {
		return err
	}
	if err := in.folders(ctx, folders...); err != nil {
		return err
	}
	program, err := puppetProgram(ctx, in)
	if err != nil {
		return err
	}
	manifest, err := puppetManifest(ctx, in)
	if err != nil {
		return err
	}

	words := slices.Clone(c.Options.V)
	if modules := guestFolders(c.ModulePath.V); len(modules) > 0 {
		words = append(words, "--modulepath", strings.Join(append(modules, "/etc/puppet/modules"), ":"))
	}
	if name, ok := c.HieraConfigPath.Get(); ok {
		from, pathErr := s.hostPath(t.Machine.ProjectDir(), name)
		if pathErr != nil {
			return pathErr
		}
		hiera := path.Join(c.TempDir.V, "hiera.yaml")
		if err = in.put(ctx, "copy hiera_config_path", from, hiera, private); err != nil {
			return err
		}
		words = append(words, "--hiera_config="+hiera)
	}
	words = append(words, "--color=false", "--detailed-exitcodes")
	if v, ok := c.EnvironmentPath.Get(); ok {
		words = append(words, "--environmentpath", v.Guest, "--environment", c.Environment.V)
	}

	env := variables(c.EnvironmentVariables.V)
	switch {
	case len(c.Facter.V) == 0:
	case c.StructuredFacts.V:
		// JSON is YAML too.
		text, jsonErr := json.Marshal(c.Facter.V)
		if jsonErr != nil {
			return fmt.Errorf("write the facts of Puppet: %w", jsonErr)
		}
		own, testErr := in.test(ctx, "test -d /opt/puppetlabs", true)
		if testErr != nil {
			return testErr
		}
		dir := debianFacts
		if own {
			dir = puppetFacts
		}
		if err = in.write(ctx, "copy the facts", string(text)+"\n", path.Join(dir, factsFile), private); err != nil {
			return err
		}
	default:
		env += facts(c.Facter.V)
	}

	line := env + quote(program) + " apply " + strings.Join(quoted(append(words, manifest)), " ")
	if dir := c.WorkingDirectory.V; dir != "" {
		line = "cd " + quote(dir) + " && " + line
	}
	if c.EnvironmentPath.State == config.Set {
		in.ui.Info("Running Puppet with environment " + c.Environment.V + "...")
	} else {
		in.ui.Info("Running Puppet with " + c.ManifestFile.V + "...")
	}
	return puppetRun(ctx, in, "run puppet apply", line)
}

// certificateName is what Puppet takes as the name of a node.
var certificateName = regexp.MustCompile(`^[a-z0-9._-]+$`)

// puppetServer runs "puppet agent" once against a server.
func (s provisioning) puppetServer(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) (err error) {
	in, c := newInside(t, p), p.Puppet
	program, err := puppetProgram(ctx, in)
	if err != nil {
		return err
	}
	words := append([]string{"agent", "--onetime", "--no-daemonize"}, c.Options.V...)
	// Without puppet_node, a machine with a hostname goes by it, and another
	// one by the name of its box where that can be a name.
	vm := t.Machine.Config().VM
	node := c.Node.V
	if node == "" && vm.Hostname.V == "" && certificateName.MatchString(vm.Box.V) {
		node = vm.Box.V
	}
	if node != "" {
		words = append(words, "--certname", node)
	}
	if c.ClientCertPath.State == config.Set {
		in.ui.Info("Uploading client certificate and private key...")
		dir, scratchErr := in.scratch(ctx, "", true)
		if scratchErr != nil {
			return scratchErr
		}
		defer func() { err = errors.Join(err, in.remove(ctx, "remove the key of Puppet", dir)) }()
		certificate, pathErr := s.hostPath(t.Machine.ProjectDir(), c.ClientCertPath.V)
		if pathErr != nil {
			return pathErr
		}
		key, keyErr := s.secretFile(in, "client_private_key_path", c.ClientPrivateKeyPath.V)
		if keyErr != nil {
			return keyErr
		}
		certificates, keys := path.Join(dir, "certs"), path.Join(dir, "private_keys")
		if err = in.put(ctx, "copy client_cert_path", certificate, path.Join(certificates, node+".pem"), public); err != nil {
			return err
		}
		if err = in.put(ctx, "copy client_private_key_path", key, path.Join(keys, node+".pem"), private); err != nil {
			return err
		}
		words = append(words, "--certdir="+certificates, "--privatekeydir="+keys)
	}
	words = append(words, "--color=false", "--server", c.Server.V, "--detailed-exitcodes")
	in.ui.Info("Running Puppet agent...")
	return puppetRun(ctx, in, "run puppet agent", facts(c.Facter.V)+quote(program)+" "+strings.Join(quoted(words), " "))
}

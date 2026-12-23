// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// Puppet configures the puppet and puppet_server provisioners. The first runs
// "puppet apply", the second "puppet agent".
type Puppet struct {
	// Of both.
	BinaryPath Value[string]
	Facter     Value[map[string]any]
	Options    Value[[]string] // one word each
	Sensitive  Value[bool]     // keeps facts and variables out of the output

	// Of puppet only.
	StructuredFacts      Value[bool]
	HieraConfigPath      Value[string]
	ManifestFile         Value[string]
	ManifestsPath        Value[ToolFolder]
	Environment          Value[string]
	EnvironmentPath      Value[ToolFolder]
	EnvironmentVariables Value[[]EnvVar]
	ModulePath           Value[[]ToolFolder]
	SyncedFolderType     Value[string]
	SyncedFolderArgs     Value[[]string]
	TempDir              Value[string]
	WorkingDirectory     Value[string]

	// Of puppet_server only.
	Server               Value[string]
	Node                 Value[string]
	ClientCertPath       Value[string]
	ClientPrivateKeyPath Value[string]
}

func isPuppet(kind string) bool { return kind == "puppet" || kind == "puppet_server" }

var puppetCommonFields = fields[Puppet]{
	key("binary_path", func(p *Puppet) *Value[string] { return &p.BinaryPath }, readLine),
	dataKey("facter", func(p *Puppet) *Value[map[string]any] { return &p.Facter }),
	key("options", func(p *Puppet) *Value[[]string] { return &p.Options }, readOptions),
	key("sensitive", func(p *Puppet) *Value[bool] { return &p.Sensitive }, readBool),
}

var puppetFields = append(slices.Clone(puppetCommonFields),
	key("structured_facts", func(p *Puppet) *Value[bool] { return &p.StructuredFacts }, readBool),
	key("hiera_config_path", func(p *Puppet) *Value[string] { return &p.HieraConfigPath }, readLine),
	key("manifest_file", func(p *Puppet) *Value[string] { return &p.ManifestFile }, readLine),
	key("manifests_path", func(p *Puppet) *Value[ToolFolder] { return &p.ManifestsPath }, readToolFolder),
	key("environment", func(p *Puppet) *Value[string] { return &p.Environment }, readLine),
	key("environment_path", func(p *Puppet) *Value[ToolFolder] { return &p.EnvironmentPath }, readToolFolder),
	key("environment_variables", func(p *Puppet) *Value[[]EnvVar] { return &p.EnvironmentVariables }, readVariables),
	key("module_path", func(p *Puppet) *Value[[]ToolFolder] { return &p.ModulePath }, readHostFolders),
	key("synced_folder_type", func(p *Puppet) *Value[string] { return &p.SyncedFolderType }, readName),
	key("synced_folder_args", func(p *Puppet) *Value[[]string] { return &p.SyncedFolderArgs }, readArray),
	key("temp_dir", func(p *Puppet) *Value[string] { return &p.TempDir }, readLine),
	key("working_directory", func(p *Puppet) *Value[string] { return &p.WorkingDirectory }, readLine),
)

var puppetServerFields = append(slices.Clone(puppetCommonFields),
	key("puppet_server", func(p *Puppet) *Value[string] { return &p.Server }, readLine),
	key("puppet_node", func(p *Puppet) *Value[string] { return &p.Node }, readLine),
	key("client_cert_path", func(p *Puppet) *Value[string] { return &p.ClientCertPath }, readLine),
	key("client_private_key_path", func(p *Puppet) *Value[string] { return &p.ClientPrivateKeyPath }, readLine),
)

func puppetFieldsOf(kind string) fields[Puppet] {
	if kind == "puppet_server" {
		return puppetServerFields
	}
	return puppetFields
}

func (d *decoder) puppetOption(p *Provisioner, e source.Entry) {
	if e.Key == "nfs" && p.Type == "puppet" {
		d.warnf(e.Pos, "puppet.nfs is deprecated; use synced_folder_type")
		on, err := readBool(e.Value)
		switch {
		case err != nil:
			d.errorf(e.Pos, "puppet.nfs: %v", err)
		case on:
			p.Puppet.SyncedFolderType = set("nfs", e.Pos)
		default:
			p.Puppet.SyncedFolderType = Value[string]{State: Null, Pos: e.Pos}
		}
		return
	}
	assign(d, puppetFieldsOf(p.Type), p.Puppet, p.Type, e.Key, e.Value, e.Pos)
}

func (p *Puppet) hostSettings() []hostSetting {
	return []hostSetting{
		{"manifests_path", p.ManifestsPath.State == Set && !p.ManifestsPath.V.InGuest},
		{"environment_path", p.EnvironmentPath.State == Set && !p.EnvironmentPath.V.InGuest},
		foldersOfHost("module_path", p.ModulePath),
		namesHost("hiera_config_path", p.HieraConfigPath),
		namesHost("synced_folder_type", p.SyncedFolderType),
		namesHost("synced_folder_args", p.SyncedFolderArgs),
		namesHost("client_cert_path", p.ClientCertPath),
		namesHost("client_private_key_path", p.ClientPrivateKeyPath),
	}
}

func (p *Puppet) secretsOf() []string {
	if !p.Sensitive.V {
		return nil
	}
	values := textsIn(p.Facter.V)
	for _, e := range p.EnvironmentVariables.V {
		values = append(values, e.Value)
	}
	return shownForms(values)
}

// finalized returns a copy with the defaults of Vagrant.
func (p *Puppet) finalized(kind string, s shares) *Puppet {
	out := *p
	fallback(&out.Facter, map[string]any{})
	fallback(&out.Options, []string{})
	boolDefault(&out.Sensitive, false)
	if kind == "puppet_server" {
		fallback(&out.Server, "puppet")
		return &out
	}
	boolDefault(&out.StructuredFacts, false)
	fallback(&out.EnvironmentVariables, []EnvVar{})
	fallback(&out.TempDir, "/tmp/vagrant-puppet")
	if out.EnvironmentPath.State != Set {
		fallback(&out.ManifestsPath, ToolFolder{Path: "manifests"})
		fallback(&out.ManifestFile, "default.pp")
		fallback(&out.Environment, "")
	}
	fallback(&out.Environment, "production")

	temp := out.TempDir.V
	place := func(v *Value[ToolFolder], guest string) {
		switch {
		case v.State != Set:
		case v.V.InGuest:
			v.V.Guest = path.Clean(v.V.Path)
		default:
			s.place(&v.V, guest, v.Pos)
		}
	}
	place(&out.EnvironmentPath, path.Join(temp, "environments"))
	// Without a manifest file the manifests come from the environment.
	if out.ManifestFile.State == Set {
		place(&out.ManifestsPath, path.Join(temp, "manifests-"+folderName(s.disk.expand(out.ManifestsPath.V.Path))))
	}
	out.ModulePath.V = slices.Clone(out.ModulePath.V)
	for i := range out.ModulePath.V {
		f := &out.ModulePath.V[i]
		s.place(f, path.Join(temp, "modules-"+folderName(s.disk.expand(f.Path))), out.ModulePath.Pos)
	}
	return &out
}

var environmentName = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func (c *checker) puppet(p *Provisioner, fail failure) {
	s := p.Puppet
	wantGuestPaths(fail, named{"binary_path", s.BinaryPath}, named{"temp_dir", s.TempDir},
		named{"working_directory", s.WorkingDirectory})
	for name, value := range s.Facter.V {
		if !variableName.MatchString(name) {
			fail(s.Facter.Pos, "facter: %q cannot be the name of a fact", name)
		}
		switch value.(type) {
		case []any, map[string]any:
			if !s.StructuredFacts.V {
				fail(s.Facter.Pos, "facter: the fact %q is a list or a hash, which needs structured_facts = true "+
					"of the puppet provisioner", name)
			}
		}
	}
	if p.Type == "puppet_server" {
		c.puppetServer(s, fail)
		return
	}

	c.wantFiles(fail, named{"hiera_config_path", s.HieraConfigPath})
	manifests, hasManifests := s.ManifestsPath.Get()
	environments, hasEnvironments := s.EnvironmentPath.Get()
	file, hasFile := s.ManifestFile.Get()
	for _, x := range []struct {
		name   string
		folder ToolFolder
		used   bool
		pos    source.Pos
	}{
		{"manifests_path", manifests, hasManifests, s.ManifestsPath.Pos},
		{"environment_path", environments, hasEnvironments, s.EnvironmentPath.Pos},
	} {
		switch {
		case !x.used:
		case x.folder.InGuest && !path.IsAbs(x.folder.Path):
			fail(x.pos, "%s: %q must be a path of the machine that starts with /", x.name, x.folder.Path)
		case x.folder.Missing:
			fail(x.pos, "%s: the directory %q does not exist", x.name, x.folder.Path)
		}
	}
	for _, f := range s.ModulePath.V {
		if f.Missing {
			fail(s.ModulePath.Pos, "module_path: the directory %q does not exist", f.Path)
		}
	}
	switch {
	case hasManifests && !hasFile:
		fail(s.ManifestsPath.Pos, "manifests_path beside environment_path needs manifest_file")
	case hasFile && !hasManifests:
		fail(s.ManifestFile.Pos, "manifest_file needs manifests_path")
	case hasFile && !manifests.InGuest && !manifests.Missing && !c.exists(filepath.Join(c.expand(manifests.Path), file)):
		fail(s.ManifestFile.Pos, "the manifest %q does not exist in %q", file, manifests.Path)
	}
	if hasEnvironments {
		switch name := s.Environment.V; {
		case !environmentName.MatchString(name):
			fail(s.Environment.Pos, "environment: %q is not a name of letters, digits and _", name)
		case !environments.InGuest && !environments.Missing && !c.exists(filepath.Join(c.expand(environments.Path), name)):
			fail(s.Environment.Pos, "the environment %q does not exist in %q", name, environments.Path)
		}
	} else if s.Environment.V != "" {
		fail(s.Environment.Pos, "environment needs environment_path")
	}
	if s.SyncedFolderArgs.State == Set && s.SyncedFolderType.V != "rsync" {
		fail(s.SyncedFolderArgs.Pos, `synced_folder_args are arguments of rsync and need synced_folder_type = "rsync"`)
	}
}

func (c *checker) puppetServer(s *Puppet, fail failure) {
	if argumentProblem(s.Server.V) != "" {
		fail(s.Server.Pos, "puppet_server %s", argumentProblem(s.Server.V))
	}
	if node, ok := s.Node.Get(); ok && (argumentProblem(node) != "" || strings.Contains(node, "/")) {
		fail(s.Node.Pos, "puppet_node: %q cannot be the name of a certificate", node)
	}
	certificate, private := s.ClientCertPath, s.ClientPrivateKeyPath
	c.wantFiles(fail, named{"client_cert_path", certificate}, named{"client_private_key_path", private})
	switch {
	case (certificate.State == Set) != (private.State == Set):
		pos := certificate.Pos
		if certificate.State != Set {
			pos = private.Pos
		}
		fail(pos, "client_cert_path and client_private_key_path are needed together")
	case certificate.State == Set && s.Node.State != Set:
		fail(certificate.Pos, "client_cert_path needs puppet_node, the name in the certificate")
	}
}

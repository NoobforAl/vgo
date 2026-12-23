// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"regexp"
	"strings"
)

// CFEngine configures the cfengine provisioner.
type CFEngine struct {
	AmPolicyHub         Value[bool]
	ExtraAgentArgs      Value[[]string] // one word each
	Classes             Value[[]string]
	DebRepoFile         Value[string]
	DebRepoLine         Value[string]
	FilesPath           Value[string] // a directory of this computer
	ForceBootstrap      Value[bool]
	Install             Value[string] // InstallMissing, InstallNever or InstallForce
	Mode                Value[string] // "bootstrap" or "single_run"
	PolicyServerAddress Value[string]
	RepoGPGKeyURL       Value[string]
	RunFile             Value[string] // a file of this computer
	UploadPath          Value[string]
	YumRepoFile         Value[string]
	YumRepoURL          Value[string]
	PackageName         Value[string]
}

// cfengineRepository is where cfengine.com keeps its packages. The addresses
// Vagrant has lead there.
const cfengineRepository = "https://cfengine-package-repos.s3.amazonaws.com/pub"

var (
	className       = regexp.MustCompile(`^[A-Za-z0-9_:.|&!()]+$`)
	packageName     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+_=-]*$`)
	policyAddress   = regexp.MustCompile(`^[A-Za-z0-9:\[][A-Za-z0-9.:\[\]_-]*$`)
	repositoryOnApt = regexp.MustCompile(`^deb\s`)
)

var cfengineFields = fields[CFEngine]{
	key("am_policy_hub", func(c *CFEngine) *Value[bool] { return &c.AmPolicyHub }, readBool),
	key("extra_agent_args", func(c *CFEngine) *Value[[]string] { return &c.ExtraAgentArgs }, readWords),
	key("classes", func(c *CFEngine) *Value[[]string] { return &c.Classes }, readArguments),
	key("deb_repo_file", func(c *CFEngine) *Value[string] { return &c.DebRepoFile }, readLine),
	key("deb_repo_line", func(c *CFEngine) *Value[string] { return &c.DebRepoLine }, readLine),
	key("files_path", func(c *CFEngine) *Value[string] { return &c.FilesPath }, readLine),
	key("force_bootstrap", func(c *CFEngine) *Value[bool] { return &c.ForceBootstrap }, readBool),
	key("install", func(c *CFEngine) *Value[string] { return &c.Install }, readInstall),
	key("mode", func(c *CFEngine) *Value[string] { return &c.Mode }, oneOf("bootstrap", "single_run")),
	key("policy_server_address", func(c *CFEngine) *Value[string] { return &c.PolicyServerAddress }, readLine),
	key("repo_gpg_key_url", func(c *CFEngine) *Value[string] { return &c.RepoGPGKeyURL }, readURL),
	key("run_file", func(c *CFEngine) *Value[string] { return &c.RunFile }, readLine),
	key("upload_path", func(c *CFEngine) *Value[string] { return &c.UploadPath }, readLine),
	key("yum_repo_file", func(c *CFEngine) *Value[string] { return &c.YumRepoFile }, readLine),
	key("yum_repo_url", func(c *CFEngine) *Value[string] { return &c.YumRepoURL }, readURL),
	key("package_name", func(c *CFEngine) *Value[string] { return &c.PackageName }, readLine),
}

func (c *CFEngine) hostSettings() []hostSetting {
	return []hostSetting{namesHost("files_path", c.FilesPath), namesHost("run_file", c.RunFile)}
}

// finalized returns a copy with the defaults of Vagrant, but for the addresses
// of the packages.
func (c *CFEngine) finalized() *CFEngine {
	out := *c
	boolDefault(&out.AmPolicyHub, false)
	boolDefault(&out.ForceBootstrap, false)
	fallback(&out.Install, InstallMissing)
	fallback(&out.Mode, "bootstrap")
	fallback(&out.DebRepoFile, "/etc/apt/sources.list.d/cfengine-community.list")
	fallback(&out.DebRepoLine, "deb "+cfengineRepository+"/apt/packages stable main")
	fallback(&out.RepoGPGKeyURL, cfengineRepository+"/gpg.key")
	fallback(&out.UploadPath, "/tmp/vagrant-cfengine-file")
	fallback(&out.YumRepoFile, "/etc/yum.repos.d/cfengine-community.repo")
	fallback(&out.YumRepoURL, cfengineRepository+"/yum/$basearch")
	fallback(&out.PackageName, "cfengine-community")
	return &out
}

func (c *checker) cfengine(s *CFEngine, fail failure) {
	wantGuestPaths(fail, named{"deb_repo_file", s.DebRepoFile}, named{"yum_repo_file", s.YumRepoFile},
		named{"upload_path", s.UploadPath})
	c.wantFiles(fail, named{"run_file", s.RunFile})
	if name, ok := s.FilesPath.Get(); ok && !c.isDir(name) {
		fail(s.FilesPath.Pos, "files_path: the directory %q does not exist", name)
	}
	address, hasAddress := s.PolicyServerAddress.Get()
	switch {
	case hasAddress && !policyAddress.MatchString(address):
		fail(s.PolicyServerAddress.Pos, "policy_server_address: %q is not an address", address)
	case s.Mode.V == "bootstrap" && !hasAddress && !s.AmPolicyHub.V:
		fail(s.PolicyServerAddress.Pos, "the bootstrap mode needs policy_server_address, or am_policy_hub = true")
	}
	for _, name := range s.Classes.V {
		if !className.MatchString(name) {
			fail(s.Classes.Pos, "classes: %q is not a class", name)
		}
	}
	if !packageName.MatchString(s.PackageName.V) {
		fail(s.PackageName.Pos, "package_name: %q is not the name of a package", s.PackageName.V)
	}
	if !repositoryOnApt.MatchString(s.DebRepoLine.V) || strings.Contains(s.DebRepoLine.V, "\n") {
		fail(s.DebRepoLine.Pos, `deb_repo_line must start with "deb "`)
	}
}

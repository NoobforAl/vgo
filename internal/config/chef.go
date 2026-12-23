// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"regexp"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// Chef configures the chef_solo, chef_zero, chef_client and chef_apply
// provisioners.
type Chef struct {
	// Of all four.
	BinaryPath            Value[string]
	BinaryEnv             Value[[]EnvVar]
	Product               Value[string]
	Install               Value[string] // InstallMissing, InstallNever or InstallForce
	LogLevel              Value[string]
	Channel               Value[string]
	Version               Value[string] // or "latest"
	OmnibusURL            Value[string]
	InstallerDownloadPath Value[string]
	LicenseID             Value[string] // a secret: Chef's packages need one
	Sensitive             Value[bool]   // keeps the values of JSON out of the output

	// Of all but chef_apply.
	Arguments         Value[[]string] // one word each
	Attempts          Value[int]
	CustomConfigPath  Value[string]
	DataBagSecretPath Value[string] // encrypted_data_bag_secret_key_path
	Environment       Value[string]
	Formatter         Value[string]
	HTTPProxy         Value[string]
	HTTPProxyUser     Value[string]
	HTTPProxyPass     Value[string]
	HTTPSProxy        Value[string]
	HTTPSProxyUser    Value[string]
	HTTPSProxyPass    Value[string]
	NoProxy           Value[string]
	JSON              Value[map[string]any]
	NodeName          Value[string]
	ProvisioningPath  Value[string]
	RunList           Value[[]string]
	FileCachePath     Value[string]
	FileBackupPath    Value[string]
	VerboseLogging    Value[bool]
	EnableReporting   Value[bool]

	// Of chef_solo and chef_zero.
	CookbooksPath    Value[[]ToolFolder]
	DataBagsPath     Value[[]ToolFolder]
	EnvironmentsPath Value[[]ToolFolder]
	NodesPath        Value[[]ToolFolder]
	RolesPath        Value[[]ToolFolder]
	SyncedFolderType Value[string]
	RecipeURL        Value[string] // chef_solo only
	LegacyMode       Value[bool]   // chef_solo only

	// Of chef_client.
	ServerURL            Value[string]
	ClientKeyPath        Value[string]
	DeleteClient         Value[bool] // true is refused
	DeleteNode           Value[bool] // true is refused
	ValidationKeyPath    Value[string]
	ValidationClientName Value[string]

	// Of chef_apply.
	Recipe     Value[string]
	UploadPath Value[string]
}

func isChef(kind string) bool { return strings.HasPrefix(kind, "chef_") }

// chefProducts are the products of the installer, by the server that has them.
var chefProducts = map[string]string{
	"chef": "https://omnitruck.chef.io", "chef-workstation": "https://omnitruck.chef.io",
	"cinc": "https://omnitruck.cinc.sh", "cinc-workstation": "https://omnitruck.cinc.sh",
}

var (
	runListItem = regexp.MustCompile(`^(recipe|role)\[.+\]$`)
	plainWord   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

func readWord(v source.Value) (string, error) {
	s, err := readName(v)
	if err == nil && !plainWord.MatchString(s) {
		err = wrongKind("a word of letters, digits and . _ -", v)
	}
	return s, err
}

var chefLevels = []string{"auto", "trace", "debug", "info", "warn", "error", "fatal"}

var chefCommonFields = fields[Chef]{
	key("binary_path", func(c *Chef) *Value[string] { return &c.BinaryPath }, readLine),
	key("binary_env", func(c *Chef) *Value[[]EnvVar] { return &c.BinaryEnv }, readAssignments),
	key("product", func(c *Chef) *Value[string] { return &c.Product }, readWord),
	key("install", func(c *Chef) *Value[string] { return &c.Install }, readInstall),
	key("log_level", func(c *Chef) *Value[string] { return &c.LogLevel }, oneOf(chefLevels...)),
	key("channel", func(c *Chef) *Value[string] { return &c.Channel }, readWord),
	key("version", func(c *Chef) *Value[string] { return &c.Version }, readVersion),
	key("omnibus_url", func(c *Chef) *Value[string] { return &c.OmnibusURL }, readURL),
	key("installer_download_path", func(c *Chef) *Value[string] { return &c.InstallerDownloadPath }, readLine),
	key("license_id", func(c *Chef) *Value[string] { return &c.LicenseID }, readLine),
	key("sensitive", func(c *Chef) *Value[bool] { return &c.Sensitive }, readBool),
}

var chefRunnerFields = append(slices.Clone(chefCommonFields),
	key("arguments", func(c *Chef) *Value[[]string] { return &c.Arguments }, readWords),
	key("attempts", func(c *Chef) *Value[int] { return &c.Attempts }, readStrictInt),
	key("custom_config_path", func(c *Chef) *Value[string] { return &c.CustomConfigPath }, readLine),
	key("encrypted_data_bag_secret_key_path", func(c *Chef) *Value[string] { return &c.DataBagSecretPath }, readLine),
	key("environment", func(c *Chef) *Value[string] { return &c.Environment }, readLine),
	key("formatter", func(c *Chef) *Value[string] { return &c.Formatter }, readLine),
	key("http_proxy", func(c *Chef) *Value[string] { return &c.HTTPProxy }, readLine),
	key("http_proxy_user", func(c *Chef) *Value[string] { return &c.HTTPProxyUser }, readLine),
	key("http_proxy_pass", func(c *Chef) *Value[string] { return &c.HTTPProxyPass }, readLine),
	key("https_proxy", func(c *Chef) *Value[string] { return &c.HTTPSProxy }, readLine),
	key("https_proxy_user", func(c *Chef) *Value[string] { return &c.HTTPSProxyUser }, readLine),
	key("https_proxy_pass", func(c *Chef) *Value[string] { return &c.HTTPSProxyPass }, readLine),
	key("no_proxy", func(c *Chef) *Value[string] { return &c.NoProxy }, readLine),
	dataKey("json", func(c *Chef) *Value[map[string]any] { return &c.JSON }),
	key("node_name", func(c *Chef) *Value[string] { return &c.NodeName }, readLine),
	key("provisioning_path", func(c *Chef) *Value[string] { return &c.ProvisioningPath }, readLine),
	key("file_cache_path", func(c *Chef) *Value[string] { return &c.FileCachePath }, readLine),
	key("file_backup_path", func(c *Chef) *Value[string] { return &c.FileBackupPath }, readLine),
	key("verbose_logging", func(c *Chef) *Value[bool] { return &c.VerboseLogging }, readBool),
	key("enable_reporting", func(c *Chef) *Value[bool] { return &c.EnableReporting }, readBool),
	runListField(),
)

// runListField is run_list, which later layers add to.
func runListField() field[Chef] {
	at := func(c *Chef) *Value[[]string] { return &c.RunList }
	out := key("run_list", at, readLines)
	out.merge = func(dst, src *Chef) {
		if from := src.RunList; from.State == Set {
			dst.RunList = set(append(slices.Clone(dst.RunList.V), from.V...), from.Pos)
		}
	}
	return out
}

var chefZeroFields = append(slices.Clone(chefRunnerFields),
	key("cookbooks_path", func(c *Chef) *Value[[]ToolFolder] { return &c.CookbooksPath }, readToolFolders),
	key("data_bags_path", func(c *Chef) *Value[[]ToolFolder] { return &c.DataBagsPath }, readToolFolders),
	key("environments_path", func(c *Chef) *Value[[]ToolFolder] { return &c.EnvironmentsPath }, readToolFolders),
	key("nodes_path", func(c *Chef) *Value[[]ToolFolder] { return &c.NodesPath }, readToolFolders),
	key("roles_path", func(c *Chef) *Value[[]ToolFolder] { return &c.RolesPath }, readToolFolders),
	key("synced_folder_type", func(c *Chef) *Value[string] { return &c.SyncedFolderType }, readName),
)

var chefSoloFields = append(slices.Clone(chefZeroFields),
	key("recipe_url", func(c *Chef) *Value[string] { return &c.RecipeURL }, readURL),
	key("legacy_mode", func(c *Chef) *Value[bool] { return &c.LegacyMode }, readBool),
)

var chefClientFields = append(slices.Clone(chefRunnerFields),
	key("chef_server_url", func(c *Chef) *Value[string] { return &c.ServerURL }, readURL),
	key("client_key_path", func(c *Chef) *Value[string] { return &c.ClientKeyPath }, readLine),
	key("delete_client", func(c *Chef) *Value[bool] { return &c.DeleteClient }, readBool),
	key("delete_node", func(c *Chef) *Value[bool] { return &c.DeleteNode }, readBool),
	key("validation_key_path", func(c *Chef) *Value[string] { return &c.ValidationKeyPath }, readLine),
	key("validation_client_name", func(c *Chef) *Value[string] { return &c.ValidationClientName }, readLine),
)

var chefApplyFields = append(slices.Clone(chefCommonFields),
	key("recipe", func(c *Chef) *Value[string] { return &c.Recipe }, readString),
	key("upload_path", func(c *Chef) *Value[string] { return &c.UploadPath }, readLine),
)

func chefFields(kind string) fields[Chef] {
	switch kind {
	case "chef_solo":
		return chefSoloFields
	case "chef_zero":
		return chefZeroFields
	case "chef_client":
		return chefClientFields
	default:
		return chefApplyFields
	}
}

func (d *decoder) chefOption(p *Provisioner, e source.Entry) {
	if (e.Key == "add_recipe" || e.Key == "add_role") && p.Type != "chef_apply" {
		d.errorf(e.Pos, "%s.%s is a method: write %s \"NAME\" in Ruby, or run_list = [...] in HCL", p.Type, e.Key, e.Key)
		return
	}
	assign(d, chefFields(p.Type), p.Chef, p.Type, e.Key, e.Value, e.Pos)
}

// chefCall reads add_recipe or add_role.
func (d *decoder) chefCall(p *Provisioner, c source.Call) {
	d.noBlock(c)
	method := strings.Join(c.Path, ".")
	kind, ok := map[string]string{"add_recipe": "recipe", "add_role": "role"}[method]
	if !ok {
		d.noSuchMethod(p, c, "add_recipe", "add_role")
		return
	}
	if len(c.Args) != 1 || len(c.Kwargs) > 0 {
		d.errorf(c.Pos, "%s.%s takes one name", p.Type, method)
		return
	}
	name, err := readName(c.Args[0])
	if err != nil || argumentProblem(name) != "" {
		d.errorf(c.Pos, "%s.%s takes the name of a %s", p.Type, method, kind)
		return
	}
	if !strings.HasPrefix(name, kind+"[") || !strings.HasSuffix(name, "]") {
		name = kind + "[" + name + "]"
	}
	p.Chef.RunList = set(append(slices.Clone(p.Chef.RunList.V), name), c.Pos)
}

func (c *Chef) hostSettings() []hostSetting {
	return []hostSetting{
		namesHost("custom_config_path", c.CustomConfigPath),
		namesHost("encrypted_data_bag_secret_key_path", c.DataBagSecretPath),
		namesHost("validation_key_path", c.ValidationKeyPath),
		namesHost("synced_folder_type", c.SyncedFolderType),
		foldersOfHost("cookbooks_path", c.CookbooksPath),
		foldersOfHost("data_bags_path", c.DataBagsPath),
		foldersOfHost("environments_path", c.EnvironmentsPath),
		foldersOfHost("nodes_path", c.NodesPath),
		foldersOfHost("roles_path", c.RolesPath),
	}
}

// secretsOf returns what must not be shown.
func (c *Chef) secretsOf() []string {
	values := []string{c.LicenseID.V, c.HTTPProxyPass.V, c.HTTPSProxyPass.V}
	if c.Sensitive.V {
		values = append(values, textsIn(c.JSON.V)...)
		for _, e := range c.BinaryEnv.V {
			values = append(values, e.Value)
		}
	}
	return shownForms(values)
}

// finalized returns a copy with the defaults of Vagrant.
func (c *Chef) finalized(p *Provisioner, s shares) *Chef {
	out := *c
	fallback(&out.Product, "chef")
	fallback(&out.Install, InstallMissing)
	fallback(&out.LogLevel, "info")
	fallback(&out.Channel, "stable")
	fallback(&out.Version, "latest")
	if out.Version.V == "" {
		out.Version.V = "latest"
	}
	fallback(&out.OmnibusURL, chefProducts[out.Product.V])
	boolDefault(&out.Sensitive, false)
	if p.Type == "chef_apply" {
		fallback(&out.UploadPath, "/tmp/vagrant-chef-apply")
		return &out
	}
	fallback(&out.Attempts, 1)
	fallback(&out.JSON, map[string]any{})
	fallback(&out.ProvisioningPath, "/tmp/vagrant-chef")
	fallback(&out.FileCachePath, "/var/chef/cache")
	fallback(&out.FileBackupPath, "/var/chef/backup")
	boolDefault(&out.VerboseLogging, false)
	boolDefault(&out.EnableReporting, p.Type != "chef_zero")
	if p.Type == "chef_client" {
		fallback(&out.ClientKeyPath, "/etc/chef/client.pem")
		fallback(&out.ValidationClientName, "chef-validator")
		boolDefault(&out.DeleteClient, false)
		boolDefault(&out.DeleteNode, false)
		return &out
	}
	boolDefault(&out.LegacyMode, false)
	if out.CookbooksPath.State == Unset {
		folders := []ToolFolder{{Path: "cookbooks", InGuest: true}}
		if out.RecipeURL.State != Set {
			folders = slices.Insert(folders, 0, ToolFolder{Path: "cookbooks"})
		}
		out.CookbooksPath = set(folders, p.Pos)
	}
	base := out.ProvisioningPath.V
	for _, x := range out.folders() {
		v := *x.v
		v.V = slices.Clone(v.V)
		for i := range v.V {
			f := &v.V[i]
			if f.InGuest {
				f.Guest = inTool(base, f.Path)
				continue
			}
			s.place(f, inTool(base, folderName(s.disk.expand(f.Path))+"/"+x.end), v.Pos)
		}
		*x.v = v
	}
	return &out
}

type chefFolders struct {
	name, end string
	v         *Value[[]ToolFolder]
}

func (c *Chef) folders() []chefFolders {
	return []chefFolders{
		{"cookbooks_path", "cookbooks", &c.CookbooksPath},
		{"roles_path", "roles", &c.RolesPath},
		{"data_bags_path", "data_bags", &c.DataBagsPath},
		{"environments_path", "environments", &c.EnvironmentsPath},
		{"nodes_path", "nodes", &c.NodesPath},
	}
}

func (c *checker) chef(p *Provisioner, fail failure) {
	s := p.Chef
	if _, known := chefProducts[s.Product.V]; !known && s.Install.V != InstallNever {
		fail(s.Product.Pos, "vgo cannot install the product %q; accepted: chef, chef-workstation, cinc, "+
			"cinc-workstation. With install = false it uses what the machine has", s.Product.V)
	}
	wantGuestPaths(fail, named{"binary_path", s.BinaryPath}, named{"installer_download_path", s.InstallerDownloadPath},
		named{"upload_path", s.UploadPath}, named{"provisioning_path", s.ProvisioningPath},
		named{"file_cache_path", s.FileCachePath}, named{"file_backup_path", s.FileBackupPath},
		named{"client_key_path", s.ClientKeyPath})
	if p.Type == "chef_apply" {
		if strings.TrimSpace(s.Recipe.V) == "" {
			fail(s.Recipe.Pos, "recipe is required: the text of the recipe")
		}
		return
	}
	c.wantFiles(fail, named{"custom_config_path", s.CustomConfigPath},
		named{"encrypted_data_bag_secret_key_path", s.DataBagSecretPath})
	if s.Attempts.V < 1 {
		fail(s.Attempts.Pos, "attempts must be 1 or more")
	}
	for _, item := range s.RunList.V {
		if strings.ContainsAny(item, "[]") && !runListItem.MatchString(item) {
			fail(s.RunList.Pos, `run_list: %q is not "recipe[name]" or "role[name]"`, item)
		}
	}
	if p.Type == "chef_client" {
		c.chefServer(s, fail)
		return
	}

	if len(s.CookbooksPath.V) == 0 {
		fail(s.CookbooksPath.Pos, "cookbooks_path is required")
	}
	environments := s.EnvironmentsPath
	switch {
	case s.Environment.V != "" && len(environments.V) == 0:
		fail(s.Environment.Pos, "environment needs environments_path")
	case len(environments.V) > 1:
		fail(environments.Pos, "environments_path takes one directory: Chef reads no other")
	}
	for _, f := range environments.V {
		if f.Missing {
			fail(environments.Pos, "environments_path: the directory %q does not exist", f.Path)
		}
	}
	if p.Type != "chef_zero" {
		return
	}
	switch nodes := s.NodesPath; {
	case len(nodes.V) == 0:
		fail(nodes.Pos, "nodes_path is required")
	case !slices.ContainsFunc(nodes.V, func(f ToolFolder) bool { return !f.Missing }):
		fail(nodes.Pos, "nodes_path: the directory %q does not exist", nodes.V[0].Path)
	}
}

func (c *checker) chefServer(s *Chef, fail failure) {
	if s.ServerURL.State != Set {
		fail(s.ServerURL.Pos, "chef_server_url is required")
	}
	if s.ValidationKeyPath.State != Set {
		fail(s.ValidationKeyPath.Pos, "validation_key_path is required")
	}
	c.wantFiles(fail, named{"validation_key_path", s.ValidationKeyPath})
	for _, x := range []struct {
		name string
		v    Value[bool]
	}{{"delete_client", s.DeleteClient}, {"delete_node", s.DeleteNode}} {
		if x.v.V {
			fail(x.v.Pos, "%s is not implemented yet: it needs knife, which Chef does not install with its client "+
				"any more; remove it with knife on your computer after \"vgo destroy\"", x.name)
			c.found[len(c.found)-1].NotImplemented = true
		}
	}
}

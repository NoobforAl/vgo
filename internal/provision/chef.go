// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

const (
	typeChefSolo   = "chef_solo"
	typeChefClient = "chef_client"
	typeChefApply  = "chef_apply"

	// chefNodeFile keeps the node name vgo made up for a machine.
	chefNodeFile = "chef_node_name"
	// chefUnlicensed is how Chef ends when nobody accepted its license.
	chefUnlicensed = 172
	// chefPause is how long to wait before another attempt, in pauses.
	chefPause = 10
)

// chefPrograms is what each product of the installer leaves in the machine.
var chefPrograms = map[string]string{
	"chef": "/opt/chef/bin/chef-client", "chef-workstation": "/opt/chef-workstation/bin/chef",
	"cinc": "/opt/cinc/bin/cinc-client", "cinc-workstation": "/opt/cinc-workstation/bin/cinc",
}

// installChef installs Chef when install asks for it.
func installChef(ctx context.Context, in inside) error {
	c := in.p.Chef
	if c.Install.V == config.InstallNever {
		return nil
	}
	installed := func() (bool, error) {
		at := quote(chefPrograms[c.Product.V])
		line := "test -x " + at
		if c.Version.V != "latest" {
			line += " && " + at + " --version" + noInput + " | grep -qwF -- " + quote(c.Version.V)
		}
		return in.test(ctx, line, true)
	}
	if c.Install.V != config.InstallForce {
		if there, err := installed(); err != nil || there {
			return err
		}
	}
	licensed := c.LicenseID.V != ""
	if c.Product.V == "chef" && !licensed && c.OmnibusURL.V == "https://omnitruck.chef.io" {
		return ErrChefLicense.With("provisioner", label(in.p))
	}
	if !in.packaged() {
		return ErrInstall.With("provisioner", label(in.p)).With("software", "Chef").With("guest", in.t.Guest.Name()).
			With("supported", packagedGuests)
	}
	in.ui.Detail("Installing " + c.Product.V + " (" + c.Version.V + ")...")
	if err := in.needCurl(ctx, "Chef"); err != nil {
		return err
	}
	words := []string{"-P", c.Product.V, "-c", c.Channel.V}
	if c.Version.V != "latest" {
		words = append(words, "-v", c.Version.V)
	}
	if dir := c.InstallerDownloadPath.V; dir != "" {
		words = append(words, "-d", dir)
	}
	env := ""
	if licensed {
		env = "CHEF_LICENSE_KEY=" + quote(c.LicenseID.V) + " "
	}
	// Not "curl | bash": a download that fails must not look like a success.
	line := `script=$(mktemp) && curl -fsSL -o "$script" ` + quote(strings.TrimSuffix(c.OmnibusURL.V, "/")+"/install.sh") +
		" && " + env + `bash "$script" ` + strings.Join(quoted(words), " ") + noInput +
		`; status=$?; rm -f "$script"; test $status -eq 0`
	if err := in.sudo(ctx, "install "+c.Product.V, line); err != nil {
		return err
	}
	there, err := installed()
	if err == nil && !there {
		err = ErrInstallFailed.With("provisioner", label(in.p)).With("software", c.Product.V)
	}
	return err
}

// chefProgram is the command that starts a program of Chef, checked to be there.
func chefProgram(ctx context.Context, in inside, name string) (string, error) {
	c := in.p.Chef
	if c.BinaryPath.V != "" {
		name = path.Join(c.BinaryPath.V, name)
	}
	there, err := in.test(ctx, "command -v "+quote(name)+" >/dev/null", true)
	if err != nil {
		return "", err
	}
	if !there {
		return "", ErrToolMissing.With("provisioner", label(in.p)).With("program", name).
			With("advice", "Set install to true, or binary_path to the directory it is in.")
	}
	return variables(c.BinaryEnv.V) + quote(name), nil
}

// chefEnded explains how a run of Chef ended.
func chefEnded(in inside, status int) error {
	if status == 0 {
		return nil
	}
	hint := ""
	if status == chefUnlicensed {
		hint = " Chef runs only after its license is accepted, which vgo does not do for you: " +
			"set binary_env = \"CHEF_LICENSE=accept\" if you do."
	}
	return ErrChefConverge.With("provisioner", label(in.p)).With("status", status).With("hint", hint)
}

// chefApply runs one recipe.
func (s provisioning) chefApply(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) error {
	in, c := newInside(t, p), p.Chef
	if err := installChef(ctx, in); err != nil {
		return err
	}
	command, err := chefProgram(ctx, in, "chef-apply")
	if err != nil {
		return err
	}
	recipe := path.Join(c.UploadPath.V, "recipe-"+sha1Hex(c.Recipe.V)+".rb")
	if err = in.write(ctx, "copy the recipe", c.Recipe.V, recipe, private); err != nil {
		return err
	}
	in.ui.Info("Running chef-apply...")
	status, err := in.stream(ctx, command+" "+quote(recipe)+" --log_level "+quote(c.LogLevel.V)+noInput, true)
	if err != nil {
		return err
	}
	return chefEnded(in, status)
}

// chefNode is the name of the machine for Chef: node_name, the hostname, or one
// that is made up once for a machine.
func chefNode(in inside) (string, error) {
	if name := in.p.Chef.NodeName.V; name != "" {
		return name, nil
	}
	if name := in.t.Machine.Config().VM.Hostname.V; name != "" {
		return name, nil
	}
	data := in.t.Machine.Data()
	kept, err := data.ReadFile(chefNodeFile)
	if name := strings.TrimSpace(string(kept)); err == nil && name != "" {
		return name, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err //nolint:wrapcheck // already names the machine
	}
	random := make([]byte, 4)
	_, _ = rand.Read(random) // never fails
	name := "vagrant-" + hex.EncodeToString(random)
	return name, data.WriteFile(chefNodeFile, []byte(name)) //nolint:wrapcheck // already names the file
}

// rubyText writes a string as Ruby reads it, with nothing in it expanded.
func rubyText(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(s) + "'"
}

func rubyTexts(all []string) string {
	out := make([]string, len(all))
	for i, s := range all {
		out[i] = rubyText(s)
	}
	return "[" + strings.Join(out, ", ") + "]"
}

// guestFolders are the places in the machine of the folders that are there.
func guestFolders(all []config.ToolFolder) []string {
	var out []string
	for _, f := range all {
		if !f.Missing {
			out = append(out, f.Guest)
		}
	}
	return out
}

// chefFiles are the names of what vgo writes below provisioning_path.
type chefFiles struct{ config, json, custom, dataBagSecret, validationKey string }

func filesOfChef(p *config.Provisioner) chefFiles {
	base := p.Chef.ProvisioningPath.V
	name := "client.rb"
	if p.Type == typeChefSolo {
		name = "solo.rb"
	}
	return chefFiles{
		config: path.Join(base, name), json: path.Join(base, "dna.json"), custom: path.Join(base, "custom-config.rb"),
		dataBagSecret: path.Join(base, "encrypted_data_bag_secret_key"), validationKey: path.Join(base, "validation.pem"),
	}
}

// chefConfig is the configuration file of chef-solo or chef-client.
func chefConfig(p *config.Provisioner, node string, files chefFiles) string {
	c := p.Chef
	var out strings.Builder
	out.WriteString("# Generated by vgo\n")
	raw := func(name, value string) { out.WriteString(name + " " + value + "\n") }
	text := func(name, value string) {
		if value != "" {
			raw(name, rubyText(value))
		}
	}
	text("node_name", node)
	raw("log_level", ":"+c.LogLevel.V)
	raw("verbose_logging", fmt.Sprint(c.VerboseLogging.V))
	raw("enable_reporting", fmt.Sprint(c.EnableReporting.V))
	text("file_cache_path", c.FileCachePath.V)
	text("file_backup_path", c.FileBackupPath.V)
	text("environment", c.Environment.V)
	if p.Type == typeChefClient {
		raw("log_location", "STDOUT")
		text("chef_server_url", c.ServerURL.V)
		text("validation_client_name", c.ValidationClientName.V)
		text("validation_key", files.validationKey)
		text("client_key", c.ClientKeyPath.V)
	} else {
		raw("cookbook_path", rubyTexts(guestFolders(c.CookbooksPath.V)))
		for _, x := range []struct {
			name    string
			folders []config.ToolFolder
		}{{"role_path", c.RolesPath.V}, {"data_bag_path", c.DataBagsPath.V}, {"node_path", c.NodesPath.V}} {
			// chef-solo reads a list only where there are several.
			switch all := guestFolders(x.folders); len(all) {
			case 0:
			case 1:
				text(x.name, all[0])
			default:
				raw(x.name, rubyTexts(all))
			}
		}
		if all := guestFolders(c.EnvironmentsPath.V); len(all) > 0 {
			text("environment_path", all[0])
		}
		text("recipe_url", c.RecipeURL.V)
		if p.Type != typeChefSolo {
			raw("local_mode", "true")
			raw("chef_zero.enabled", "true")
		}
	}
	if c.DataBagSecretPath.State == config.Set {
		text("encrypted_data_bag_secret", files.dataBagSecret)
	}
	text("http_proxy", c.HTTPProxy.V)
	text("http_proxy_user", c.HTTPProxyUser.V)
	text("http_proxy_pass", c.HTTPProxyPass.V)
	text("https_proxy", c.HTTPSProxy.V)
	text("https_proxy_user", c.HTTPSProxyUser.V)
	text("https_proxy_pass", c.HTTPSProxyPass.V)
	text("no_proxy", c.NoProxy.V)
	text("add_formatter", c.Formatter.V)
	if c.CustomConfigPath.State == config.Set {
		raw("Chef::Config.from_file", rubyText(files.custom))
	}
	return out.String()
}

// chef runs chef-solo, or chef-client with or without a server.
func (s provisioning) chef(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) (err error) {
	in, c := newInside(t, p), p.Chef
	if err = installChef(ctx, in); err != nil {
		return err
	}
	var all []config.ToolFolder
	for _, v := range []config.Value[[]config.ToolFolder]{
		c.CookbooksPath, c.RolesPath, c.DataBagsPath, c.EnvironmentsPath, c.NodesPath,
	} {
		all = append(all, v.V...)
	}
	if err = in.folders(ctx, all...); err != nil {
		return err
	}
	name := "chef-client"
	if p.Type == typeChefSolo {
		name = "chef-solo"
	}
	command, err := chefProgram(ctx, in, name)
	if err != nil {
		return err
	}

	files := filesOfChef(p)
	directories := []string{c.ProvisioningPath.V, c.FileBackupPath.V, c.FileCachePath.V}
	if p.Type == typeChefClient {
		directories = append(directories, path.Dir(c.ClientKeyPath.V))
	}
	if err = in.sudo(ctx, "make the directories of Chef", "mkdir -p -- "+strings.Join(quoted(directories), " ")); err != nil {
		return err
	}
	// The keys are needed for this run only.
	defer func() {
		err = errors.Join(err, in.remove(ctx, "remove the keys of Chef", files.dataBagSecret, files.validationKey))
	}()
	if err = s.chefUploads(ctx, in, files); err != nil {
		return err
	}
	if c.RunList.State == config.Set && len(c.RunList.V) == 0 || c.RunList.State == config.Unset {
		in.ui.Warn("The run list of Chef is empty. This may not be what you want.")
	}

	words := []string{"--config", files.config, "--json-attributes", files.json}
	if p.Type == "chef_zero" {
		words = append(words, "--local-mode")
	}
	if c.LegacyMode.V {
		words = append(words, "--legacy-mode")
	}
	words = append(words, "--log_level", c.LogLevel.V, "--no-color", "--force-formatter")
	words = append(words, c.Arguments.V...)
	return s.converge(ctx, in, name, command+" "+strings.Join(quoted(words), " ")+noInput)
}

// chefUploads copies the configuration and the keys into the machine.
func (s provisioning) chefUploads(ctx context.Context, in inside, files chefFiles) error {
	c := in.p.Chef
	for _, x := range []struct {
		setting, to string
		v           config.Value[string]
	}{
		{"validation_key_path", files.validationKey, c.ValidationKeyPath},
		{"encrypted_data_bag_secret_key_path", files.dataBagSecret, c.DataBagSecretPath},
	} {
		name, ok := x.v.Get()
		if !ok {
			continue
		}
		from, err := s.secretFile(in, x.setting, name)
		if err != nil {
			return err
		}
		if err = in.put(ctx, "copy "+x.setting, from, x.to, private); err != nil {
			return err
		}
	}
	if name, ok := c.CustomConfigPath.Get(); ok {
		from, err := s.hostPath(in.t.Machine.ProjectDir(), name)
		if err != nil {
			return err
		}
		if err = in.put(ctx, "copy custom_config_path", from, files.custom, private); err != nil {
			return err
		}
	}
	attributes := maps.Clone(c.JSON.V)
	if len(c.RunList.V) > 0 {
		attributes["run_list"] = c.RunList.V
	}
	text, err := json.MarshalIndent(attributes, "", "  ")
	if err != nil {
		return fmt.Errorf("write the json of Chef: %w", err)
	}
	if err = in.write(ctx, "copy the json of Chef", string(text)+"\n", files.json, private); err != nil {
		return err
	}
	node, err := chefNode(in)
	if err != nil {
		return err
	}
	return in.write(ctx, "copy the configuration of Chef", chefConfig(in.p, node, files), files.config, private)
}

// converge runs Chef, as often as attempts says until it succeeds.
func (s provisioning) converge(ctx context.Context, in inside, name, line string) error {
	for attempt := 1; ; attempt++ {
		if attempt == 1 {
			in.ui.Info("Running " + name + "...")
		} else {
			in.ui.Info("Running " + name + " again (failed to converge)...")
		}
		status, err := in.stream(ctx, line, true)
		if err != nil {
			return err
		}
		if status == 0 || attempt >= in.p.Chef.Attempts.V || status == chefUnlicensed {
			return chefEnded(in, status)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait to run Chef again: %w", ctx.Err())
		case <-time.After(chefPause * s.pause):
		}
		// The recipe may have restarted the machine.
		wait, cancel := context.WithTimeout(ctx, time.Duration(in.t.Machine.Config().VM.BootTimeout.V)*time.Second)
		err = in.t.Communicator.WaitReady(wait)
		cancel()
		if err != nil {
			return err //nolint:wrapcheck // the communicator says what failed
		}
	}
}

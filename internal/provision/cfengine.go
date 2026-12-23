// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import (
	"context"
	"errors"
	"path"
	"strings"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/guest"
)

const (
	cfengineHome  = "/var/cfengine"
	cfengineAgent = cfengineHome + "/bin/cf-agent"
	// cfenginePromises checks a policy file.
	cfenginePromises = cfengineHome + "/bin/cf-promises"
	// cfengineKey is trusted by apt. apt-key, which Vagrant uses, is gone.
	cfengineKey = "/etc/apt/trusted.gpg.d/cfengine-community.asc"
)

// installCFEngine adds the repository of CFEngine and installs the package.
func installCFEngine(ctx context.Context, in inside) error {
	c := in.p.CFEngine
	const what = "install CFEngine"
	name := in.t.Guest.Name()
	if !in.packaged() {
		return ErrInstall.With("provisioner", label(in.p)).With("software", "CFEngine").With("guest", name).
			With("supported", packagedGuests)
	}
	in.ui.Info("Installing CFEngine onto the machine...")
	if err := in.needCurl(ctx, "CFEngine"); err != nil {
		return err
	}
	key, packaged := quote(c.RepoGPGKeyURL.V), quote(c.PackageName.V)
	switch guest.Family(name) {
	case guest.Debian, guest.Ubuntu:
		if err := in.write(ctx, "write deb_repo_file", c.DebRepoLine.V+"\n", c.DebRepoFile.V, public); err != nil {
			return err
		}
		return in.sudo(ctx, what,
			"curl -fsSL -o "+cfengineKey+" "+key+" && chmod 0644 "+cfengineKey,
			apt+"update -y -qq",
			apt+"install -y -qq "+packaged)
	case guest.SUSE:
		return in.sudo(ctx, what,
			"rpm --import "+key,
			"zypper -n repos CFEngine >/dev/null 2>&1 || zypper -n addrepo -t YUM "+quote(c.YumRepoURL.V)+" CFEngine",
			"zypper -n install "+packaged)
	default:
		text := "[cfengine-repository]\nname=CFEngine Community Yum Repository\nbaseurl=" + c.YumRepoURL.V +
			"\nenabled=1\ngpgcheck=1\ngpgkey=" + c.RepoGPGKeyURL.V + "\n"
		if err := in.write(ctx, "write yum_repo_file", text, c.YumRepoFile.V, public); err != nil {
			return err
		}
		manager, err := rpmManager(ctx, in)
		if err != nil {
			return err
		}
		return in.sudo(ctx, what, "rpm --import "+key, manager+" -y install "+packaged)
	}
}

// ensureCFEngine installs CFEngine when install asks for it.
func ensureCFEngine(ctx context.Context, in inside) error {
	installed := func() (bool, error) { return in.test(ctx, "test -x "+cfengineAgent, true) }
	there, err := installed()
	if err != nil {
		return err
	}
	switch install := in.p.CFEngine.Install.V; {
	case there && install != config.InstallForce:
		return nil
	case install == config.InstallNever:
		return ErrToolMissing.With("provisioner", label(in.p)).With("program", cfengineAgent).
			With("advice", "Set install to true, or install CFEngine with a shell provisioner.")
	}
	if err = installCFEngine(ctx, in); err != nil {
		return err
	}
	if there, err = installed(); err == nil && !there {
		err = ErrInstallFailed.With("provisioner", label(in.p)).With("software", "CFEngine")
	}
	return err
}

// cfengineFiles copies files_path over the directory of CFEngine.
func (s provisioning) cfengineFiles(ctx context.Context, in inside, name string) (err error) {
	from, err := s.hostPath(in.t.Machine.ProjectDir(), name)
	if err != nil {
		return err
	}
	in.ui.Info("Copying the 'files_path' files...")
	dir, err := in.scratch(ctx, "", false)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, in.remove(ctx, "remove a temporary directory", dir)) }()
	files := path.Join(dir, "files")
	if err = in.t.Communicator.Upload(ctx, from+"/.", files); err != nil {
		return err //nolint:wrapcheck // the communicator says what failed
	}
	return in.sudo(ctx, "copy files_path", "cp -R -- "+quote(files+"/.")+" "+cfengineHome)
}

// bootstrapCFEngine makes the machine a client of its policy server, or the
// server.
func bootstrapCFEngine(ctx context.Context, in inside, agent func(what string, words ...string) error) error {
	c := in.p.CFEngine
	if err := in.sudo(ctx, "protect the keys of CFEngine",
		"test ! -d "+cfengineHome+"/ppkeys || chmod -R go-rwx "+cfengineHome+"/ppkeys"); err != nil {
		return err
	}
	if !c.ForceBootstrap.V {
		done, err := in.test(ctx, "test -f "+cfengineHome+"/policy_server.dat", true)
		if err != nil {
			return err
		}
		if done {
			in.ui.Info("CFEngine doesn't require bootstrap. Not bootstrapping.")
			return nil
		}
	}
	address := c.PolicyServerAddress.V
	if address == "" {
		found, err := in.output(ctx, "read the address of the machine", "hostname -I", false)
		if err != nil {
			return err
		}
		first, _, _ := strings.Cut(found, " ")
		if address = strings.TrimSpace(first); address == "" {
			return ErrInvalid.With("provisioner", label(in.p)).
				With("reason", "the address of the machine is not known; set policy_server_address")
		}
		in.ui.Info("Auto-detected the address of the policy hub: " + address)
	}
	in.ui.Info("Bootstrapping CFEngine with policy server: " + address + "...")
	if err := agent("bootstrap CFEngine", "--bootstrap", address); err != nil {
		return err
	}
	if !c.AmPolicyHub.V {
		return nil
	}
	in.ui.Info("Bootstrapping the policy hub...")
	classes := cfengineClasses(c)
	failsafe := cfengineHome + "/masterfiles/failsafe.cf"
	there, err := in.test(ctx, "test -f "+failsafe, true)
	if err != nil {
		return err
	}
	if there { // newer versions have it built in, and the bootstrap ran it
		if err = agent("run failsafe.cf", append([]string{"-KI", "-f", failsafe}, classes...)...); err != nil {
			return err
		}
	}
	return agent("run the policy", append(append([]string{"-KI"}, classes...), c.ExtraAgentArgs.V...)...)
}

func cfengineClasses(c *config.CFEngine) []string {
	out := make([]string, len(c.Classes.V))
	for i, name := range c.Classes.V {
		out[i] = "-D" + name
	}
	return out
}

// cfengine installs CFEngine, bootstraps it and runs a policy file. As in
// Vagrant, a promise that is not kept shows in the output only: cf-agent ends
// with status 0 then.
func (s provisioning) cfengine(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) error {
	in, c := newInside(t, p), p.CFEngine
	if err := ensureCFEngine(ctx, in); err != nil {
		return err
	}
	if name, ok := c.FilesPath.Get(); ok {
		if err := s.cfengineFiles(ctx, in, name); err != nil {
			return err
		}
	}
	agent := func(what string, words ...string) error {
		return in.execute(ctx, what, cfengineAgent+" "+strings.Join(quoted(words), " ")+noInput, true)
	}
	if c.Mode.V == "bootstrap" {
		if err := bootstrapCFEngine(ctx, in, agent); err != nil {
			return err
		}
	}
	name, ok := c.RunFile.Get()
	if !ok {
		return nil
	}
	in.ui.Info("Running the CFEngine file " + name + "...")
	from, err := s.hostPath(t.Machine.ProjectDir(), name)
	if err != nil {
		return err
	}
	if err = in.put(ctx, "copy run_file", from, c.UploadPath.V, private); err != nil {
		return err
	}
	// With a file that it cannot read cf-agent runs its failsafe policy instead and
	// ends with status 0.
	if err = in.execute(ctx, "check "+name, cfenginePromises+" -f "+quote(c.UploadPath.V)+noInput, true); err != nil {
		return err
	}
	words := append([]string{"-KI", "-f", c.UploadPath.V}, cfengineClasses(c)...)
	return agent("run "+name, append(words, c.ExtraAgentArgs.V...)...)
}

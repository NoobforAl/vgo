// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/download"
)

const (
	saltBootstrap = "https://github.com/saltstack/salt-bootstrap/releases/latest/download/bootstrap-salt.sh"
	// The script has about 10,000 lines.
	saltBootstrapLimit = 8 << 20
	saltEtc            = "/etc/salt"
	// saltTries is how often the minions are asked whether they are there.
	saltTries = 30
)

var sha256Text = regexp.MustCompile(`\b[a-f0-9]{64}\b`)

// saltScript downloads the bootstrap script of Salt and compares it with the
// checksum published beside it.
func (s provisioning) saltScript(ctx context.Context, in inside) (string, error) {
	fail := func(reason string, err error) error {
		return ErrScript.With("provisioner", label(in.p)).With("reason", reason).Wrap(err)
	}
	if s.Fetcher == nil {
		return "", fail("vgo was built without a way to download it", nil)
	}
	body, _, _, err := s.Fetcher.Get(ctx, download.Request{URL: saltBootstrap}, saltBootstrapLimit)
	if err != nil {
		return "", fail("the bootstrap script of Salt could not be downloaded", err)
	}
	sums, _, _, err := s.Fetcher.Get(ctx, download.Request{URL: saltBootstrap + ".sha256"}, 1<<16)
	if err != nil {
		return "", fail("the checksum of the bootstrap script of Salt could not be downloaded", err)
	}
	sum := sha256.Sum256(body)
	if want := sha256Text.Find(sums); !bytes.Equal(want, []byte(hex.EncodeToString(sum[:]))) {
		return "", fail("the bootstrap script of Salt does not have the published SHA-256 checksum", nil)
	}
	return string(body), nil
}

// saltInstalled says whether the programs that are asked for are there.
func saltInstalled(ctx context.Context, in inside) (bool, error) {
	c := in.p.Salt
	var programs []string
	if !c.NoMinion.V {
		programs = append(programs, "salt-minion", "salt-call")
	}
	if c.InstallMaster.V {
		programs = append(programs, "salt-master")
	}
	if c.InstallSyndic.V {
		programs = append(programs, "salt-syndic")
	}
	for _, name := range programs {
		there, err := in.test(ctx, "command -v "+name+" >/dev/null", true)
		if err != nil || !there {
			return false, err
		}
	}
	return true, nil
}

// quietly shows the output of a command when verbose is set or it fails.
func (in inside) quietly(ctx context.Context, what, line string) error {
	var held []string
	alone := false
	status, err := in.streamTo(ctx, func(s string) {
		// The salt command ends with status 0 then.
		alone = alone || strings.Contains(s, "The salt master could not be contacted")
		if in.p.Salt.Verbose.V {
			in.ui.Detail(s)
		} else {
			held = append(held, s)
		}
	}, line, true)
	if err == nil && status == 0 && !alone {
		return nil
	}
	for _, s := range held {
		in.ui.Detail(s)
	}
	switch {
	case err != nil:
		return err
	case status == 0:
		return ErrSalt.With("provisioner", label(in.p)).With("what", what).
			With("reason", "the Salt master is not running in the machine")
	}
	return ErrCommand.With("provisioner", label(in.p)).With("what", what).With("status", status)
}

// saltFiles copies the configuration and the keys to where the bootstrap script
// takes them from. It returns whether there are any.
func (s provisioning) saltFiles(ctx context.Context, in inside, dir string) (bool, error) {
	c := in.p.Salt
	found := false
	for _, x := range []struct {
		setting, name string
		v             config.Value[string]
		text, secret  bool
	}{
		{"minion_config", "minion", c.MinionConfig, false, false},
		{"minion_json_config", "minion", c.MinionJSON, true, false}, // JSON is YAML too
		{"master_config", "master", c.MasterConfig, false, false},
		{"master_json_config", "master", c.MasterJSON, true, false},
		{"grains_config", "grains", c.GrainsConfig, false, false},
		{"minion_key", "minion.pem", c.MinionKey, false, true},
		{"minion_pub", "minion.pub", c.MinionPub, false, false},
		{"master_key", "master.pem", c.MasterKey, false, true},
		{"master_pub", "master.pub", c.MasterPub, false, false},
	} {
		value, ok := x.v.Get()
		if !ok {
			continue
		}
		found = true
		what, to := "copy "+x.setting, path.Join(dir, x.name)
		if x.text {
			if err := in.write(ctx, what, value+"\n", to, public); err != nil {
				return false, err
			}
			continue
		}
		mode, find := public, func() (string, error) { return s.hostPath(in.t.Machine.ProjectDir(), value) }
		if x.secret {
			mode, find = private, func() (string, error) { return s.secretFile(in, x.setting, value) }
		}
		from, err := find()
		if err != nil {
			return false, err
		}
		if err = in.put(ctx, what, from, to, mode); err != nil {
			return false, err
		}
	}
	return found, nil
}

// saltSetup installs Salt and puts its configuration in place with the
// bootstrap script. The minion keys of a master are given only to a run that
// installs or configures.
func (s provisioning) saltSetup(ctx context.Context, in inside) (err error) {
	c := in.p.Salt
	install := c.AlwaysInstall.V
	if !install {
		there, testErr := saltInstalled(ctx, in)
		if testErr != nil {
			return testErr
		}
		install = !there
	}
	// Nobody but root may enter it, so the keys are safe there.
	dir, err := in.scratch(ctx, c.TempConfigDir.V, true)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, in.remove(ctx, "remove the files of Salt", dir)) }()
	configure, err := s.saltFiles(ctx, in, dir)
	if err != nil {
		return err
	}
	seed := path.Join(dir, "minion-seed-keys")
	for _, k := range c.SeedMaster.V {
		from, pathErr := s.hostPath(in.t.Machine.ProjectDir(), k.Path)
		if pathErr != nil {
			return pathErr
		}
		if err = in.put(ctx, "copy seed_master", from, path.Join(seed, k.Minion), public); err != nil {
			return err
		}
	}
	if !install && !configure && len(c.SeedMaster.V) == 0 {
		in.ui.Detail("Salt did not need installing or configuring.")
		return saltNames(ctx, in)
	}

	words := append([]string{}, c.BootstrapOptions.V...)
	if configure || !install {
		words = append(words, "-F", "-c", dir)
	}
	if len(c.SeedMaster.V) > 0 {
		words = append(words, "-k", seed)
	}
	flag := func(on bool, name string) {
		if on {
			words = append(words, name)
		}
	}
	flag(!install, "-C")
	flag(c.InstallMaster.V, "-M")
	flag(c.InstallSyndic.V, "-S")
	flag(c.NoMinion.V, "-N")
	flag(!c.RunService.V, "-X")
	if v := c.PythonVersion.V; v != "" {
		words = append(words, "-x", "python"+v)
	}
	if install {
		if id := c.MinionID.V; id != "" {
			words = append(words, "-i", id)
		}
		if master := c.MasterID.V; master != "" {
			words = append(words, "-A", master)
		}
	}
	words = append(append(words, c.InstallType.V...), c.InstallArgs.V...)
	if v := c.Version.V; v != "" {
		words = append(words, v)
	}

	script := path.Join(dir, "bootstrap_salt.sh")
	if name, ok := c.BootstrapScript.Get(); ok {
		from, pathErr := s.hostPath(in.t.Machine.ProjectDir(), name)
		if pathErr != nil {
			return pathErr
		}
		err = in.put(ctx, "copy bootstrap_script", from, script, program)
	} else {
		body, fetchErr := s.saltScript(ctx, in)
		if fetchErr != nil {
			return fetchErr
		}
		err = in.write(ctx, "copy the bootstrap script", body, script, program)
	}
	if err != nil {
		return err
	}
	what := "configure Salt"
	if install {
		what = "install Salt"
		in.ui.Info("Bootstrapping Salt... (this may take a while)")
	} else {
		in.ui.Info("Salt binaries found. Configuring only.")
	}
	if err = in.quietly(ctx, what, quote(script)+" "+strings.Join(quoted(words), " ")+noInput); err != nil {
		return err
	}
	if !install {
		return saltNames(ctx, in)
	}
	there, err := saltInstalled(ctx, in)
	if err == nil && !there {
		err = ErrInstallFailed.With("provisioner", label(in.p)).With("software", "Salt")
	}
	return err
}

// saltNames sets the ID of the minion and the address of its master where Salt
// is installed already: the script does so only when it installs.
func saltNames(ctx context.Context, in inside) error {
	if id := in.p.Salt.MinionID.V; id != "" {
		if err := in.write(ctx, "set minion_id", id+"\n", saltEtc+"/minion_id", public); err != nil {
			return err
		}
	}
	if master := in.p.Salt.MasterID.V; master != "" {
		text, err := json.Marshal(map[string]string{"master": master})
		if err != nil {
			return fmt.Errorf("write master_id: %w", err)
		}
		return in.write(ctx, "set master_id", string(text)+"\n", saltEtc+"/minion.d/99-master-address.conf", public)
	}
	return nil
}

// minionsAnswer waits until a minion answers its master. Both may just have been
// started.
func (s provisioning) minionsAnswer(ctx context.Context, in inside) error {
	for range saltTries {
		there, err := in.test(ctx, "salt '*' test.ping --out=newline_values_only"+noInput+" 2>/dev/null | grep -q True", true)
		if err != nil || there {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for the minions: %w", ctx.Err())
		case <-time.After(s.pause):
		}
	}
	return ErrSalt.With("provisioner", label(in.p)).With("what", "apply the states").
		With("reason", "no minion answers the Salt master of the machine")
}

// salt installs and configures Salt and applies the states.
func (s provisioning) salt(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) error {
	in, c := newInside(t, p), p.Salt
	if err := s.saltSetup(ctx, in); err != nil {
		return err
	}
	sync := func() error {
		in.ui.Detail("Syncing the modules of Salt...")
		return in.quietly(ctx, "sync the modules of Salt", "salt '*' saltutil.sync_all"+noInput)
	}
	if c.RunHighstate.V {
		in.ui.Info("Calling state.highstate... (this may take a while)")
		words := []string{"salt-call", "state.highstate", "--retcode-passthrough"}
		if c.InstallMaster.V {
			if err := s.minionsAnswer(ctx, in); err != nil {
				return err
			}
			if err := sync(); err != nil {
				return err
			}
			words = []string{"salt", "*", "state.highstate", "--verbose"}
		} else if !c.Masterless.V {
			if err := in.quietly(ctx, "sync the modules of Salt", "salt-call saltutil.sync_all"+noInput); err != nil {
				return err
			}
		}
		if c.Masterless.V {
			words = append(words, "--local")
			if id := c.MinionID.V; id != "" {
				words = append(words, "--id", id)
			}
		}
		colour := "--no-color"
		if c.Colorize.V {
			colour = "--force-color"
		}
		words = append(words, "--log-level="+c.LogLevel.V, colour)
		if len(c.Pillar.V) > 0 {
			pillar, err := json.Marshal(c.Pillar.V)
			if err != nil {
				return fmt.Errorf("write the pillar: %w", err)
			}
			words = append(words, "pillar="+string(pillar))
		}
		// Only one of the two is set.
		words = append(append(words, c.CallArgs.V...), c.SaltArgs.V...)
		if err := in.quietly(ctx, "apply the states", strings.Join(quoted(words), " ")+noInput); err != nil {
			return err
		}
	}
	if len(c.Orchestrations.V) == 0 {
		return nil
	}
	if err := sync(); err != nil {
		return err
	}
	for _, name := range c.Orchestrations.V {
		in.ui.Info("Calling state.orchestrate " + name + "... (this may take a while)")
		if err := in.quietly(ctx, "run the orchestration "+name,
			"salt-run -l info state.orchestrate "+quote(name)+noInput); err != nil {
			return err
		}
	}
	return nil
}

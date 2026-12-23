// Package provision runs the provisioners of a machine, those of Vagrant and
// those that plugins provide, in Vagrant's order and as often as they ask.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package provision

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/download"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/pluginhost"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/secrets"
)

// The provisioners vgo has.
const (
	typeShell  = "shell"
	typeFile   = "file"
	typeDocker = "docker"
	typePodman = "podman"
)

// sentinelFile records that a machine was provisioned, as "1.5:<machine ID>".
const sentinelFile = "action_provision"

const (
	disabledByConfig   = "Machine not provisioned because `--no-provision` is specified."
	disabledBySentinel = "Machine already provisioned. Run `vgo provision` or use the `--provision`\n" +
		"flag to force provisioning. Provisioners marked to run always will still run."
)

// Options is what provisioning needs.
type Options struct {
	Platform platform.Platform
	// Fetcher gets a script given by URL, such as a download.Manager.
	Fetcher interface {
		Get(ctx context.Context, r download.Request, limit int64) ([]byte, http.Header, string, error)
	}
	// Scrubber receives the secrets of sensitive provisioners. It may be nil.
	Scrubber *secrets.Scrubber
	// Plugins has the provisioners of the installed plugins. Nil means none.
	Plugins pluginhost.Provisioners
	// Runner runs ansible-playbook for the "ansible" provisioner.
	Runner process.Runner
}

type provisioning struct {
	Options
	// pause is between the questions whether a daemon is up.
	pause time.Duration
}

var _ core.Provisioning = provisioning{}

// New returns the built-in provisioners, and those of o.Plugins.
func New(o Options) core.Provisioning { return provisioning{Options: o, pause: time.Second} }

// nameOf is the name a provisioner is known by: its own, else the name option
// of the shell provisioner.
func nameOf(p *config.Provisioner) string {
	if p.Name == "" && p.Shell != nil {
		return p.Shell.Name.V
	}
	return p.Name
}

// label names a provisioner in a message.
func label(p *config.Provisioner) string {
	if name := nameOf(p); name != "" {
		return strconv.Quote(name)
	}
	return strconv.Quote(p.Type)
}

// order sorts provisioners by their before and after options, as Vagrant does,
// including the order it gives several with the same target.
func order(all []*config.Provisioner) ([]*config.Provisioner, error) {
	placed := func(p *config.Provisioner) bool {
		return p.Before.State == config.Set || p.After.State == config.Set
	}
	var out, dependent, each, every []*config.Provisioner
	for _, p := range all {
		before, after := p.Before.V, p.After.V
		switch {
		case !placed(p):
			out = append(out, p)
		case before.Each || after.Each:
			each = append(each, p)
		case before.All || after.All:
			every = append(every, p)
		default:
			dependent = append(dependent, p)
		}
	}
	if len(out) == len(all) {
		return out, nil
	}

	for _, p := range dependent {
		target, offset := p.Before.V.Name, 0
		if p.Before.State != config.Set {
			target, offset = p.After.V.Name, 1
		}
		i := slices.IndexFunc(out, func(o *config.Provisioner) bool { return nameOf(o) == target })
		if i < 0 {
			return nil, ErrInvalid.With("provisioner", label(p)).
				With("reason", fmt.Sprintf("there is no provisioner %q to place it by", target))
		}
		out = slices.Insert(out, i+offset, p)
	}

	var before, after []*config.Provisioner
	for _, p := range slices.Backward(each) {
		if p.Before.State == config.Set {
			before = append(before, p)
		} else {
			after = append(after, p)
		}
	}
	if len(each) > 0 {
		var wrapped []*config.Provisioner
		for _, p := range out {
			wrapped = append(append(append(wrapped, before...), p), after...)
		}
		out = wrapped
	}

	for _, p := range slices.Backward(every) {
		if p.Before.State == config.Set {
			out = slices.Insert(out, 0, p)
		} else {
			out = append(out, p)
		}
	}
	return out, nil
}

// selected says whether a provisioner runs. only holds --provision-with;
// provisioned leaves those that run once.
func selected(p *config.Provisioner, only []string, provisioned bool) bool {
	name := nameOf(p)
	if p.Run.V == "never" {
		return name != "" && slices.Contains(only, name)
	}
	if len(only) > 0 && !slices.Contains(only, p.Type) && !slices.Contains(only, name) {
		return false
	}
	return !provisioned || p.Run.V == "always"
}

// check refuses what vgo cannot carry out.
func (s provisioning) check(m core.MachineContext, p *config.Provisioner) error {
	windows := m.Config().UsesWinRM()
	runTool := s.tool(p)
	linuxOnly := p.Container != nil || p.Ansible != nil || runTool != nil
	switch {
	case windows && linuxOnly:
		return ErrUnsupported.With("provisioner", label(p)).With("what", fmt.Sprintf("the type %q", p.Type)).
			With("reason", "vgo runs it in Linux guests only, and this one is reached with winrm.")
	case p.Type == typeShell && p.Shell != nil:
		return checkShell(p, windows)
	case p.Type == typeFile && p.File != nil:
		return checkFile(p)
	case (p.Type == typeDocker || p.Type == typePodman) && p.Container != nil:
		return nil
	case p.Type == typeAnsibleLocal && p.Ansible != nil:
		return nil
	case p.Type == typeAnsible && p.Ansible != nil:
		return s.checkHostAnsible(m, p)
	case runTool != nil, s.hasPlugin(p):
		return nil
	}
	reason := "vgo does not carry it out; --no-provision goes on without it."
	if p.Plugin {
		reason = "No installed plugin provides it; --no-provision goes on without it."
	}
	return ErrUnsupported.With("provisioner", label(p)).With("what", fmt.Sprintf("the type %q", p.Type)).
		With("reason", reason)
}

// Check reports what cannot be done. It changes nothing. The plugin of every
// selected plugin provisioner is started to check the settings.
func (s provisioning) Check(ctx context.Context, m core.MachineContext, req core.ProvisionRequest) error {
	if req.Mode == core.ProvisionDisabled {
		return nil
	}
	plan, err := order(m.Config().VM.Provisioners)
	if err != nil {
		return err
	}
	// The first interrupt ends the wait for a plugin.
	wait, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := action.Interrupted(ctx)
	go func() {
		select {
		case <-stop:
			cancel()
		case <-wait.Done():
		}
	}()
	var plugins []*config.Provisioner
	for _, p := range plan {
		if !selected(p, req.Only, false) {
			continue
		}
		if err := s.check(m, p); err != nil {
			return err
		}
		if s.hasPlugin(p) {
			plugins = append(plugins, p)
		}
	}
	// What needs no program comes first.
	for _, p := range plugins {
		if err := s.checkSettings(wait, m, p); err != nil {
			select {
			case <-stop:
				return action.ErrInterrupted.Wrap(err)
			default:
				return err
			}
		}
	}
	return nil
}

// provisioned says whether the machine was provisioned before, and records that
// it now is.
func provisioned(m core.MachineContext) (bool, error) {
	data, err := m.Data().ReadFile(sentinelFile)
	record := func() error {
		return m.Data().WriteFile(sentinelFile, []byte("1.5:"+m.ID())) //nolint:wrapcheck // already names the file
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, record()
	case err != nil:
		return false, err //nolint:wrapcheck // already names the machine
	}
	version, id, found := strings.Cut(strings.TrimSpace(string(data)), ":")
	switch {
	case !found:
		// Vagrant before 1.5 wrote a time.
		return true, record()
	case version == "1.5" && id == m.ID():
		return true, nil
	}
	return false, record()
}

// Run runs the provisioners the request and the state of the machine select.
func (s provisioning) Run(ctx context.Context, t core.ProvisionTarget, req core.ProvisionRequest) error {
	m := t.Machine
	if req.Mode == core.ProvisionDisabled {
		m.UI().Info(disabledByConfig)
		return nil
	}
	done, err := provisioned(m)
	if err != nil {
		return err
	}
	skip := done && req.Mode != core.ProvisionForced && len(req.Only) == 0
	if skip {
		m.UI().Info(disabledBySentinel)
	}
	plan, err := order(m.Config().VM.Provisioners)
	if err != nil {
		return err
	}
	for _, p := range plan {
		if !selected(p, req.Only, skip) {
			continue
		}
		if err := s.check(m, p); err != nil {
			return err
		}
		name := p.Type
		if own := nameOf(p); own != "" {
			name = own + " (" + p.Type + ")"
		}
		m.UI().Info("Running provisioner: " + name + "...")
		run := runner(s.shell)
		switch {
		case p.Plugin:
			run = s.plugin
		case p.Type == typeFile:
			run = s.file
		case p.Type == typeDocker, p.Type == typePodman:
			run = s.container
		case p.Type == typeAnsibleLocal:
			run = s.ansibleLocal
		case p.Type == typeAnsible:
			run = s.ansible
		default:
			if tool := s.tool(p); tool != nil {
				run = tool
			}
		}
		if err := run(ctx, t, p); err != nil {
			return err
		}
	}
	return nil
}

type runner func(context.Context, core.ProvisionTarget, *config.Provisioner) error

// tool returns what carries out a chef, puppet, salt or cfengine provisioner,
// or nil for any other.
func (s provisioning) tool(p *config.Provisioner) runner {
	switch {
	case p.Chef != nil && p.Type == typeChefApply:
		return s.chefApply
	case p.Chef != nil:
		return s.chef
	case p.Puppet != nil && p.Type == typePuppetServer:
		return s.puppetServer
	case p.Puppet != nil:
		return s.puppet
	case p.Salt != nil:
		return s.salt
	case p.CFEngine != nil:
		return s.cfengine
	}
	return nil
}

// hostPath makes a path of the configuration absolute, from the project.
func (s provisioning) hostPath(root, path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := s.Platform.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find the home directory: %w", err)
		}
		return filepath.Join(home, path[1:]), nil
	}
	switch {
	case filepath.IsAbs(path):
		return filepath.Clean(path), nil
	case strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`):
		return filepath.Join(filepath.VolumeName(root)+string(filepath.Separator), path), nil
	default:
		return filepath.Join(root, path), nil
	}
}

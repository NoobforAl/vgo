// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package project

import (
	"errors"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/core"
)

// ErrProvisionerFlag reports a name of --provision-with that names nothing.
var ErrProvisionerFlag = apperr.New("provisioner_flag_invalid",
	"'%{name}' is not a known provisioner. Please specify a valid\nprovisioner.").
	WithClass("Vagrant::Errors::ProvisionerFlagInvalid")

var errNoProvisioner = errors.New("no provisioner was named")

// provisionerTypes are the provisioners Vagrant ships.
var provisionerTypes = []string{
	"shell", "file", "ansible", "ansible_local", "cfengine", "chef_apply", "chef_client",
	"chef_solo", "chef_zero", "container", "docker", "podman", "puppet", "puppet_server", "salt",
}

// ProvisionFlags is what --provision, --no-provision and --provision-with say.
// As in Vagrant, the last of them decides whether provisioners run. The zero
// value is ready to use.
type ProvisionFlags struct {
	enabled *Choice
	only    []string
}

func (f *ProvisionFlags) choice() *Choice {
	if f.enabled == nil {
		f.enabled = &Choice{Value: true}
	}
	return f.enabled
}

// AddSwitch adds --provision and --no-provision.
func (f *ProvisionFlags) AddSwitch(fs *pflag.FlagSet) {
	f.enabled = Negatable(fs, "provision", true, "Enable or disable provisioning")
}

// AddWith adds --provision-with. Call it after AddSwitch, if both are wanted.
func (f *ProvisionFlags) AddWith(fs *pflag.FlagSet) {
	f.choice()
	fs.Var(provisionWith{f}, "provision-with", "Enable only certain provisioners, by type or by name.")
}

// Only returns the names of --provision-with.
func (f *ProvisionFlags) Only() []string { return slices.Clone(f.only) }

// Request is what the flags ask of provisioning.
func (f *ProvisionFlags) Request() core.ProvisionRequest {
	switch c := f.choice(); {
	case !c.Given:
		return core.ProvisionRequest{}
	case c.Value:
		return core.ProvisionRequest{Mode: core.ProvisionForced, Only: f.Only()}
	default:
		return core.ProvisionRequest{Mode: core.ProvisionDisabled}
	}
}

type provisionWith struct{ flags *ProvisionFlags }

func (provisionWith) String() string { return "" }
func (provisionWith) Type() string   { return "x,y,z" }

func (p provisionWith) Set(text string) error {
	var names []string
	for name := range strings.SplitSeq(text, ",") {
		if name = strings.TrimPrefix(strings.TrimSpace(name), ":"); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return errNoProvisioner
	}
	p.flags.only = names
	c := p.flags.choice()
	c.Given, c.Value = true, true
	return nil
}

// CheckProvisionWith refuses a name of --provision-with that is neither a
// provisioner of one of the machines nor a kind of provisioner. plugins are the
// kinds that installed plugins provide.
func CheckProvisionWith(machines []*core.Machine, only, plugins []string) error {
	for _, name := range only {
		known := slices.Contains(provisionerTypes, name) || slices.Contains(plugins, name)
		for _, m := range machines {
			for _, p := range m.Config().VM.Provisioners {
				own := p.Name
				if own == "" && p.Shell != nil {
					own = p.Shell.Name.V
				}
				known = known || own == name
			}
		}
		if !known {
			return ErrProvisionerFlag.With("name", name)
		}
	}
	return nil
}

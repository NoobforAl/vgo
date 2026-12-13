package provision

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/pluginhost"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// setupTimeout bounds how long a plugin may take to check its settings.
const setupTimeout = time.Minute

// hasPlugin reports whether an installed plugin carries out p.
func (s provisioning) hasPlugin(p *config.Provisioner) bool {
	return p.Plugin && s.Plugins != nil && slices.Contains(s.Plugins.ProvisionerTypes(), p.Type)
}

func pluginError(p *config.Provisioner, what string, err error) error {
	return ErrPlugin.With("provisioner", label(p)).With("type", p.Type).With("what", what).
		With("reason", err.Error()).Wrap(err)
}

// configure starts the plugin of p and gives it the settings. The caller calls
// end when it is done with the provisioner.
func (s provisioning) configure(ctx context.Context, m core.MachineContext, p *config.Provisioner) (sdk.Provisioner, func(), error) {
	said := func(line string) { m.UI().Detail(line) }
	made, stop, err := s.Plugins.Provisioner(ctx, p.Type, said)
	if err != nil {
		return nil, nil, pluginError(p, "could not be started", err)
	}
	end := func() {
		// What the plugin did stands; how it left is only worth a warning.
		if err := stop(); err != nil {
			m.UI().Warn(fmt.Sprintf("The plugin of the provisioner %s did not end cleanly: %s", label(p), err))
		}
	}
	limited, cancel := context.WithTimeout(ctx, setupTimeout)
	defer cancel()
	// A copy, so that the plugin cannot change the configuration.
	if err := made.Configure(limited, sdk.Values(maps.Clone(p.Settings))); err != nil {
		what := "refused its settings"
		if ctx.Err() == nil && errors.Is(limited.Err(), context.DeadlineExceeded) {
			what = fmt.Sprintf("did not check its settings within %s", setupTimeout)
		}
		end()
		return nil, nil, pluginError(p, what, err)
	}
	return made, end, nil
}

// checkSettings lets the plugin of p check what it is given, and ends it.
func (s provisioning) checkSettings(ctx context.Context, m core.MachineContext, p *config.Provisioner) error {
	_, end, err := s.configure(ctx, m, p)
	if err != nil {
		return err
	}
	end()
	return nil
}

// plugin runs a provisioner that a plugin carries out.
func (s provisioning) plugin(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) error {
	made, end, err := s.configure(ctx, t.Machine, p)
	if err != nil {
		return err
	}
	defer end()
	machine := &pluginhost.Machine{
		MachineName:  t.Machine.Name(),
		ProviderName: t.Machine.ProviderName(),
		Say:          func(msg string) { t.Machine.UI().Detail(msg) },
		Connect: func(context.Context) (core.Communicator, error) {
			if t.Communicator == nil {
				return nil, errors.New("there is no connection to the machine")
			}
			return t.Communicator, nil
		},
		Borrowed: true,
	}
	if err := made.Provision(ctx, machine); err != nil {
		return pluginError(p, "failed", err)
	}
	return nil
}

package virtualbox

import (
	"context"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

var _ core.ScriptRunner = (*provider)(nil)

// RunScript runs a script in the running machine, for the run_remote of a
// trigger.
func (p *provider) RunScript(ctx context.Context, script *config.Provisioner) error {
	access := core.ScriptAccess{
		SSHInfo: p.SSHInfo, DetectGuest: p.DetectGuest, Provisioning: p.Provisioning,
		Connect: func(m core.MachineContext, _ func(context.Context) (*core.SSHInfo, error)) (core.Communicator, error) {
			return p.connect(m)
		},
	}
	return access.Run(ctx, p.m, script) //nolint:wrapcheck // says what failed
}

package docker

import (
	"context"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

var _ core.ScriptRunner = (*provider)(nil)

// RunScript runs a script in the running container, over SSH like a
// provisioner, for the run_remote of a trigger.
func (p *provider) RunScript(ctx context.Context, script *config.Provisioner) error {
	access := core.ScriptAccess{
		Connect: p.Connect, SSHInfo: p.SSHInfo, DetectGuest: p.DetectGuest, Provisioning: p.Provisioning,
	}
	return access.Run(ctx, p.m, script) //nolint:wrapcheck // says what failed
}

package guest

import (
	"context"

	"github.com/NoobforAl/vgo/internal/core"
)

// adapted is a Communicator for a system on which commands need another start.
type adapted struct {
	core.Communicator

	// before goes in front of every command.
	before string
	// superuser changes a command for the superuser into one that the login user
	// runs. Without it config.ssh.sudo_command is used.
	superuser func(line string) string
}

func (a adapted) Execute(ctx context.Context, command core.GuestCommand) (int, error) {
	if command.Sudo && a.superuser != nil {
		command.Line, command.Sudo = a.superuser(command.Line), false
	}
	command.Line = a.before + command.Line
	return a.Communicator.Execute(ctx, command) //nolint:wrapcheck // stands in for the communicator
}

// asLogin is c on a system without sudo, where one logs in as the superuser.
func asLogin(c core.Communicator) core.Communicator {
	return adapted{Communicator: c, superuser: func(line string) string { return line }}
}

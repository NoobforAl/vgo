// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package project

import (
	"context"
	"fmt"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui"
)

// ErrInvalidUsage reports a command line with the wrong arguments.
var ErrInvalidUsage = apperr.New("cli_invalid_usage",
	"This command was not invoked properly. The help for this command is\n"+
		"available below.\n\n%{help}").
	WithClass("Vagrant::Errors::CLIInvalidUsage")

const postUp = "Machine '%s' has a post `vgo up` message. This is a message\n" +
	"from the creator of the Vagrantfile, and not from vgo itself:\n\n%s"

// NotCreated says, for a command with nothing to do with such a machine, that
// there is none. A machine removed behind vgo's back still has an ID: its action
// has to run, which clears what is left.
func NotCreated(ctx context.Context, m *core.Machine) (bool, error) {
	st, err := m.State(ctx)
	if err != nil {
		return false, err //nolint:wrapcheck // already names the machine
	}
	if st.ID != core.StateNotCreated || m.ID() != "" {
		return false, nil
	}
	m.UI().Info(NotCreatedMessage)
	return true, nil
}

// PostUpMessages shows the config.vm.post_up_message of the machines.
func PostUpMessages(u ui.UI, machines []*core.Machine) {
	for _, m := range machines {
		if message := m.Config().VM.PostUpMessage.V; message != "" {
			u.Info("")
			m.UI().Success(fmt.Sprintf(postUp, m.Name(), message))
		}
	}
}

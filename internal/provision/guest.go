// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import (
	"bytes"
	"context"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui"
)

// inside runs the commands of one provisioner in the machine. Every word of a
// command that comes from the project file must be quoted by the caller.
type inside struct {
	t  core.ProvisionTarget
	p  *config.Provisioner
	ui ui.UI
}

func newInside(t core.ProvisionTarget, p *config.Provisioner) inside {
	return inside{t: t, p: p, ui: t.Machine.UI()}
}

// quoted makes each word one word of a POSIX shell.
func quoted(words []string) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = quote(w)
	}
	return out
}

// test reports whether a command ends with status 0.
func (in inside) test(ctx context.Context, line string, sudo bool) (bool, error) {
	status, err := in.t.Communicator.Execute(ctx, core.GuestCommand{Line: line, Sudo: sudo})
	return status == 0, err //nolint:wrapcheck // the communicator says what failed
}

// stream shows what a command prints and returns its status.
func (in inside) stream(ctx context.Context, line string, sudo bool) (int, error) {
	return in.streamTo(ctx, in.ui.Detail, line, sudo)
}

func (in inside) streamTo(ctx context.Context, say func(string), line string, sudo bool) (int, error) {
	var mu sync.Mutex
	stdout := &lineWriter{mu: &mu, say: say}
	stderr := &lineWriter{mu: &mu, say: say}
	status, err := in.t.Communicator.Execute(ctx, core.GuestCommand{
		Line: line, Sudo: sudo, Stdout: stdout, Stderr: stderr,
	})
	stdout.flush()
	stderr.flush()
	return status, err //nolint:wrapcheck // the communicator says what failed
}

// execute shows what a command prints and makes a status other than 0 an error.
// What says what the command does, and holds nothing secret.
func (in inside) execute(ctx context.Context, what, line string, sudo bool) error {
	status, err := in.stream(ctx, line, sudo)
	switch {
	case err != nil:
		return err
	case status != 0:
		return ErrCommand.With("provisioner", label(in.p)).With("what", what).With("status", status)
	}
	return nil
}

// sudo runs one command after another as the superuser, stopping at the first
// that fails.
func (in inside) sudo(ctx context.Context, what string, lines ...string) error {
	for _, line := range lines {
		if err := in.execute(ctx, what, line, true); err != nil {
			return err
		}
	}
	return nil
}

// output returns what a command prints.
func (in inside) output(ctx context.Context, what, line string, sudo bool) (string, error) {
	var out, problem bytes.Buffer
	status, err := in.t.Communicator.Execute(ctx, core.GuestCommand{
		Line: line, Sudo: sudo, Stdout: &out, Stderr: &problem,
	})
	switch {
	case err != nil:
		return "", err //nolint:wrapcheck // the communicator says what failed
	case status != 0:
		if said := strings.TrimSpace(problem.String()); said != "" {
			in.ui.Detail(said)
		}
		return "", ErrCommand.With("provisioner", label(in.p)).With("what", what).With("status", status)
	}
	return strings.TrimSpace(out.String()), nil
}

// username is who vgo logs in as.
func (in inside) username() string {
	ssh := in.t.Machine.Config().SSH
	return ssh.Username.Or(ssh.Default.Username.V)
}

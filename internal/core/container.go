// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import (
	"context"
	"io"

	"github.com/NoobforAl/vgo/internal/action"
)

// Streams are what a program in a container reads from and writes to. A nil
// Stdin gives no input. With a TTY everything comes out of Stdout.
type Streams struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	// Size tells how large the terminal is now, and false when that is not
	// known. Nil means there is none.
	Size func() (columns, rows uint, ok bool)
}

// ContainerCommand is a program to run in a container. No Command means the one
// the machine is configured with.
type ContainerCommand struct {
	Command     []string
	User        string
	Interactive bool // keep standard input open
	TTY         bool
	Detach      bool // do not wait for it
}

// ContainerProvider is a provider whose machines are containers.
type ContainerProvider interface {
	// ExecContainer runs a program in the running container of the machine and
	// returns its exit status.
	ExecContainer(ctx context.Context, c ContainerCommand, s Streams) (int, error)
	// ContainerLogs writes what the container has logged. With follow it goes on
	// until the container stops or ctx ends.
	ContainerLogs(ctx context.Context, follow bool, s Streams) error
}

// ContainerRun asks the action "run_command" for a program in a container of its
// own, beside the machine. The action sets ExitCode, unless Detach is set.
type ContainerRun struct {
	ContainerCommand
	Streams  Streams
	Remove   bool // remove the container afterwards
	ExitCode int
}

// ContainerRunKey is how the request reaches the steps of "run_command".
var ContainerRunKey = action.NewKey[*ContainerRun]()

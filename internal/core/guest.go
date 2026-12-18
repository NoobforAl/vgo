// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import (
	"context"
	"io"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/hostcheck"
)

// GuestCommand is a shell command to run in a guest.
type GuestCommand struct {
	Line   string
	Sudo   bool      // run as the superuser, as config.ssh.sudo_command says
	Stdout io.Writer // nil discards
	Stderr io.Writer // nil discards
}

// Communicator runs commands in a machine and moves files.
type Communicator interface {
	// Ready reports whether the machine answers now. It does not wait.
	Ready(ctx context.Context) (bool, error)
	// WaitReady waits until the machine answers or ctx is done. A refused login
	// is waited out, because a booting system may not have its keys yet. It
	// fails at once when waiting cannot help, such as with a key that cannot be
	// read.
	WaitReady(ctx context.Context) error
	// Execute returns the exit status. The error is for a command that could
	// not be run; a non-zero status is not one.
	Execute(ctx context.Context, c GuestCommand) (int, error)
	Upload(ctx context.Context, from, to string) error
	Download(ctx context.Context, from, to string) error
	Close() error
}

// PowerShellCommunicator is a Communicator of a Windows machine: the Line of a
// GuestCommand is PowerShell, and Sudo asks for an elevated run.
type PowerShellCommunicator interface {
	Communicator
	// PowerShell marks the language of the commands. It does nothing.
	PowerShell()
}

// Guest is what vgo can ask of an operating system inside a machine.
type Guest interface {
	Name() string
	// Halt asks the system to shut down. The connection may drop before the
	// command ends, which is not an error.
	Halt(ctx context.Context, c Communicator) error
	// InsertPublicKey lets the login user log in with the key, an
	// authorized_keys line. Inserting a key twice adds it once.
	InsertPublicKey(ctx context.Context, c Communicator, publicKey string) error
	// RemovePublicKey undoes InsertPublicKey. A key that is not there is not an
	// error.
	RemovePublicKey(ctx context.Context, c Communicator, publicKey string) error
}

// BoxMetaFile is the file of a machine's data directory that records the box the
// machine was made from, as a BoxMeta in JSON.
const BoxMetaFile = "box_meta"

// BoxMeta names the box a machine was made from.
type BoxMeta struct {
	Name         string `json:"name"`
	Version      string `json:"version"`
	Provider     string `json:"provider"`
	Architecture string `json:"architecture,omitempty"`
}

// What a command tells the steps of an action. An absent value is false, which
// is always the default behaviour.
var (
	// ForceHaltKey: halt and destroy turn the machine off without asking the
	// guest to shut down.
	ForceHaltKey = action.NewKey[bool]()
	// KeepOnErrorKey: a failed up keeps the machine it created
	// (--no-destroy-on-error).
	KeepOnErrorKey = action.NewKey[bool]()
	// IgnoreDiskSpaceKey: go on although the disk looks too small.
	IgnoreDiskSpaceKey = action.NewKey[bool]()
	// ResourcesKey: the memory and processors of the computer, shared by the
	// machines of a run. Without it nothing is checked (ADR-038).
	ResourcesKey = action.NewKey[*hostcheck.Budget]()
	// ProvisionKey: what --provision, --no-provision and --provision-with say.
	ProvisionKey = action.NewKey[ProvisionRequest]()
)

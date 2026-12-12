// Package sdk is the public interface between vgo and its plugins. It is the only
// package of vgo that other projects may import.
//
// vgo cannot load plugins yet: the protocol that runs them as separate processes
// arrives in phase 10, and these interfaces may still change until then.
// Providers are not part of it until a second built-in provider has proved that
// interface.
package sdk

import (
	"context"
	"io"
)

// Plugin is everything one plugin provides.
type Plugin struct {
	Name    string
	Version string

	Commands      []Command
	Provisioners  []ProvisionerFactory
	SyncedFolders []SyncedFolderFactory
}

// Command is a subcommand of vgo.
type Command interface {
	Info() CommandInfo
	// Run returns the exit status. An error is shown to the user.
	Run(ctx context.Context, env Env, args []string) (int, error)
}

// CommandInfo describes a command in help output.
type CommandInfo struct {
	Name     string
	Synopsis string
	Flags    []Flag
}

// Flag is one option of a command.
type Flag struct {
	Name       string
	Short      string // one letter, or empty
	Usage      string
	TakesValue bool
}

// Env is the project a command runs in.
type Env interface {
	// Output writes a line for the user, with secrets masked.
	Output(msg string)
	// Error writes a line to standard error, with secrets masked.
	Error(msg string)
	// ProjectDir is the directory of the Vagrantfile, or empty outside a project.
	ProjectDir() string
	// Machines returns the machines of the project, in definition order.
	Machines(ctx context.Context) ([]Machine, error)
}

// Machine is one machine a plugin may act on.
type Machine interface {
	Name() string
	Provider() string
	// Execute runs a command in the guest and returns its exit status.
	Execute(ctx context.Context, c GuestCommand) (int, error)
	// Upload copies a file or directory from the host into the guest.
	Upload(ctx context.Context, from, to string) error
}

// GuestCommand is a command to run inside a machine.
type GuestCommand struct {
	Line   string
	Sudo   bool
	Stdout io.Writer // nil discards
	Stderr io.Writer // nil discards
}

// Values are the settings a project file gives a plugin.
type Values map[string]any

// Provisioner sets up a machine after it boots.
type Provisioner interface {
	// Configure checks and stores the settings, before any machine is touched.
	Configure(ctx context.Context, settings Values) error
	Provision(ctx context.Context, m Machine) error
	// Cleanup runs when the machine is destroyed.
	Cleanup(ctx context.Context, m Machine) error
}

// ProvisionerFactory creates provisioners of one type.
type ProvisionerFactory struct {
	Type string // the name used in the project file
	New  func() Provisioner
}

// Folder is one directory shared between the host and a machine.
type Folder struct {
	ID        string
	HostPath  string
	GuestPath string
	Options   Values
}

// SyncedFolder is one way of sharing directories with a machine.
type SyncedFolder interface {
	// Usable returns why this type cannot work with the machine, or nil.
	Usable(ctx context.Context, m Machine) error
	Enable(ctx context.Context, m Machine, folders []Folder) error
	Disable(ctx context.Context, m Machine, folders []Folder) error
	Cleanup(ctx context.Context, m Machine) error
}

// SyncedFolderFactory creates synced folders of one type.
type SyncedFolderFactory struct {
	Type     string
	Priority int // the usable type with the highest priority is the default
	New      func() SyncedFolder
}

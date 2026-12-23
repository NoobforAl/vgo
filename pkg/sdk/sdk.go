// Package sdk is the public interface between vgo and its plugins. It is the only
// package of vgo that other projects may import.
//
// A plugin is a program whose main calls Serve:
//
//	func main() {
//		sdk.Serve(sdk.Plugin{Name: "hello", Version: "0.1.0", Commands: []sdk.Command{hello{}}})
//	}
//
// "vgo plugin create" writes such a project and "vgo plugin install" adds it. A
// plugin can add commands, provisioners, synced folder types and providers. The
// interface may still change before the first release.
//
// A plugin runs on the host with the rights of the user who runs vgo.
package sdk

import (
	"context"
	"io"
)

// Plugin is everything one plugin provides. Names of plugins, commands and types
// are lower-case letters, digits, "-" and "_", and start with a letter or digit.
type Plugin struct {
	Name    string
	Version string

	Commands      []Command
	Provisioners  []ProvisionerFactory
	SyncedFolders []SyncedFolderFactory
	Providers     []ProviderFactory
}

// Command is a subcommand of vgo.
type Command interface {
	Info() CommandInfo
	// Run returns the exit status. An error is shown to the user. args are
	// the words after the command name, without the global flags of vgo. The
	// context ends when the user interrupts.
	Run(ctx context.Context, env Env, args []string) (int, error)
}

// CommandInfo describes a command in help output.
type CommandInfo struct {
	Name     string
	Synopsis string
	Flags    []Flag // for the help only; Run parses the arguments itself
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
	// Output writes a line for the user about this machine.
	Output(msg string)
	// Execute runs a command in the guest and returns its exit status. The
	// machine must be running.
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

// Values are the settings a project file gives a plugin. A value is a string,
// bool, int64, float64, nil, []any or map[string]any.
type Values map[string]any

// Provisioner sets up a machine after it boots.
type Provisioner interface {
	// Configure checks and stores the settings. vgo calls it before it creates
	// or changes a machine, and again in the run that provisions. It should
	// change nothing.
	Configure(ctx context.Context, settings Values) error
	Provision(ctx context.Context, m Machine) error
}

// ProvisionerFactory creates provisioners of one type.
type ProvisionerFactory struct {
	Type string // the name used in the project file
	New  func() Provisioner
}

// Folder is one directory shared between the host and a machine.
type Folder struct {
	ID        string
	HostPath  string // absolute
	GuestPath string
	Options   Values
}

// SyncedFolder is one way of sharing directories with a machine. A project uses
// it by naming its type in a synced folder.
type SyncedFolder interface {
	// Usable returns why this type cannot work with the machine, or nil.
	Usable(ctx context.Context, m Machine) error
	// Enable shares the folders. It runs after each boot, once the machine
	// answers, and may run again for a machine that has them already.
	Enable(ctx context.Context, m Machine, folders []Folder) error
}

// SyncedFolderFactory creates synced folders of one type.
type SyncedFolderFactory struct {
	Type string
	New  func() SyncedFolder
}

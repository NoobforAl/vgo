// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package cli

import (
	"context"

	"github.com/spf13/pflag"
)

// Source says where the words for an argument or an option come from.
type Source int

// The sources. The zero value offers nothing: the text is free.
const (
	Free Source = iota
	Files
	Commands
	Machines         // of the project
	Pushes           // of the project
	Boxes            // installed ones
	BoxProviders     // of the installed box named before
	BoxVersions      // of the installed box and provider named before
	InstalledPlugins // installed plugins
	Providers
	Tools  // that "vgo install" knows
	Shells // that completion is made for
	// MachinesOrSnapshots are the machines of the project, and the snapshots
	// that all of them have.
	MachinesOrSnapshots
	Snapshots // of the machine named before
)

// Values are the words that fit in one place of a command line.
type Values struct {
	From  Source
	Fixed []string // a small set that is always the same
}

// Completion describes what may follow a command, for shell completion. It
// changes nothing about how the command runs. Options are not listed here:
// Options asks the command itself.
type Completion struct {
	Args []Values
	// Repeat says that the last of Args may be given any number of times.
	Repeat bool
	// Flags are the options whose value is not free text, by their long name.
	Flags map[string]Values
	// Without are options the command parses but refuses here.
	Without []string
	Subs    []Subcommand
}

// Subcommand is one subcommand in a Completion.
type Subcommand struct {
	Name, Synopsis string
	Completion
}

// Options returns the options of a command, or of one of its subcommands if sub
// is not empty. It asks the command for its help, which runs nothing else, and
// takes the options instead of printing it. A command without a Completion, such
// as one of a plugin, is not asked.
func Options(ctx context.Context, base Invocation, c Command, sub string) *pflag.FlagSet {
	var options *pflag.FlagSet
	if c.Run == nil || c.Completion == nil {
		return nil
	}
	base.Args = []string{"-h"}
	if sub != "" {
		base.Args = []string{sub, "-h"}
	}
	base.describe = func(fs *pflag.FlagSet) { options = fs }
	if _, err := c.Run(ctx, &base); err != nil {
		return nil
	}
	return options
}

// completions describes the commands of the table by name.
func completions() map[string]*Completion {
	var (
		machines  = []Values{{From: Machines}}
		files     = Values{From: Files}
		boxes     = Values{From: Boxes}
		providers = Values{From: Providers}

		none = &Completion{}
		one  = &Completion{Args: machines}
		many = &Completion{Args: machines, Repeat: true}
	)
	// tls adds the download options of "vgo box" to flags.
	tls := func(flags map[string]Values) map[string]Values {
		for _, name := range []string{"cacert", "capath", "cert"} {
			flags[name] = files
		}
		return flags
	}
	snapshot := Completion{Args: []Values{{From: MachinesOrSnapshots}, {From: Snapshots}}}

	return map[string]*Completion{
		"autocomplete": {Subs: []Subcommand{
			{Name: "install", Synopsis: "Install completion in shell profiles"},
			{Name: "script", Synopsis: "Print the completion script of a shell",
				Completion: Completion{Args: []Values{{From: Shells}}}},
			{Name: "uninstall", Synopsis: "Remove completion from shell profiles"},
		}},
		"box": {Subs: []Subcommand{
			{Name: "add", Synopsis: "Install a box", Completion: Completion{
				Args: []Values{files},
				Flags: tls(map[string]Values{
					"provider":      providers,
					"checksum-type": {Fixed: []string{"md5", "sha1", "sha256", "sha384", "sha512"}},
				}),
			}},
			{Name: "list", Synopsis: "List the installed boxes"},
			{Name: "outdated", Synopsis: "Check for newer versions of boxes", Completion: Completion{Flags: tls(map[string]Values{})}},
			{Name: "prune", Synopsis: "Remove old versions of boxes", Completion: Completion{
				Flags: map[string]Values{"provider": providers, "name": boxes},
			}},
			{Name: "remove", Synopsis: "Remove an installed box", Completion: Completion{
				Args: []Values{boxes}, Flags: map[string]Values{"provider": providers},
			}},
			{Name: "repackage", Synopsis: "Make a .box file from an installed box", Completion: Completion{
				Args: []Values{boxes, {From: BoxProviders}, {From: BoxVersions}},
			}},
			{Name: "update", Synopsis: "Install the newest version of a box", Completion: Completion{
				Flags: tls(map[string]Values{"provider": providers, "box": boxes}),
			}},
		}},
		"destroy":     many,
		"docker-exec": many,
		"docker-logs": many,
		"docker-run":  one,
		"doctor":      none,
		"download": {Subs: []Subcommand{
			{Name: "clean", Synopsis: "Delete partial and left over files"},
			{Name: "list", Synopsis: "List unfinished downloads"},
			{Name: "resume", Synopsis: "Continue a download"},
		}},
		"global-status": none,
		"halt":          many,
		"help":          {Args: []Values{{From: Commands}}},
		"init": {
			Args:  []Values{boxes},
			Flags: map[string]Values{"output": files, "template": files},
		},
		"install":       {Args: []Values{{From: Tools}}},
		"list-commands": none,
		"package": {
			Args:  machines,
			Flags: map[string]Values{"output": files, "include": files, "info": files, "vagrantfile": files},
		},
		"plugin": {Subs: []Subcommand{
			{Name: "create", Synopsis: "Write a new plugin project", Completion: Completion{
				Flags: map[string]Values{
					"type": {Fixed: []string{"command", "provisioner", "provider", "synced-folder"}},
					"sdk":  files,
				},
			}},
			{Name: "install", Synopsis: "Install a plugin", Completion: Completion{Args: []Values{files}}},
			{Name: "list", Synopsis: "List the installed plugins"},
			{Name: "uninstall", Synopsis: "Remove a plugin", Completion: Completion{Args: []Values{{From: InstalledPlugins}}}},
		}},
		"port":       one,
		"powershell": one,
		"provider":   one,
		"provision":  many,
		"push":       {Args: []Values{{From: Pushes}}},
		"rdp":        one,
		"reload":     many,
		"resume":     many,
		"rsync":      many,
		"rsync-auto": many,
		// Snapshot names come only from providers that keep them in files:
		// completion must not start a program.
		"snapshot": {Subs: []Subcommand{
			{Name: "delete", Synopsis: "Delete a snapshot", Completion: snapshot},
			{Name: "list", Synopsis: "List the snapshots", Completion: *many},
			{Name: "pop", Synopsis: "Go back to the last pushed snapshot", Completion: *many},
			{Name: "push", Synopsis: "Take a snapshot to go back to with pop", Completion: *many},
			{Name: "restore", Synopsis: "Go back to a snapshot", Completion: snapshot},
			{Name: "save", Synopsis: "Take a snapshot with a name", Completion: *one},
		}},
		"ssh":        one,
		"ssh-config": many,
		"status":     many,
		"suspend":    many,
		"up":         {Args: machines, Repeat: true, Flags: map[string]Values{"provider": providers}},
		"upload": {
			// The second is the destination, or the machine if there are two.
			Args:  []Values{files, {From: Machines}, {From: Machines}},
			Flags: map[string]Values{"compression-type": {Fixed: []string{"tgz", "zip"}}},
		},
		"validate": none,
		"verify": {Subs: []Subcommand{
			{Name: "box", Synopsis: "Check the installed boxes",
				Completion: Completion{Args: []Values{boxes}, Without: []string{"checksum"}}},
			{Name: "file", Synopsis: "Check a file", Completion: Completion{Args: []Values{files}}},
			{Name: "project", Synopsis: "Check the Vagrantfile and the project state",
				Completion: Completion{Without: []string{"checksum"}}},
			{Name: "state", Synopsis: "Check the machine index", Completion: Completion{Without: []string{"checksum"}}},
		}},
		"version": none,
		"winrm": {
			Args:  machines,
			Flags: map[string]Values{"shell": {Fixed: []string{"powershell", "cmd"}}},
		},
		"winrm-config": many,
	}
}

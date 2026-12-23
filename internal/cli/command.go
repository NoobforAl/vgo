// Package cli routes command lines to commands.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package cli

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/ui"
)

// Command is one entry in the command table.
type Command struct {
	Name     string
	Aliases  []string
	Synopsis string
	Primary  bool // listed by the top-level help

	// Run returns the exit status. It is nil for a command that does not work
	// yet; set Phase or Unsupported to say why.
	Run func(ctx context.Context, inv *Invocation) (int, error)
	// StopsSafely says that Run watches Invocation.Interrupt, so that the first
	// Ctrl-C closes it instead of cancelling the context.
	StopsSafely bool
	// Phase is the roadmap phase that will add the command.
	Phase int
	// Unsupported explains why the command is missing, instead of Phase.
	Unsupported string
	// Completion describes the arguments for shell completion. Nil offers none,
	// and the command is then never asked for its options.
	Completion *Completion
}

// Invocation is what a running command receives.
type Invocation struct {
	Args     []string // arguments after the command name; global flags removed
	UI       ui.UI
	Progress ui.Progress // shows long work; App.Run makes nil ui.Discard
	Log      *slog.Logger
	Platform platform.Platform
	Runner   process.Runner
	Version  string
	// Scrubber masks secrets in output and logs. Commands add the ones they
	// learn about, such as config.vagrant.sensitive.
	Scrubber *secrets.Scrubber
	// Stdin, Stdout and Stderr are for programs that need the terminal itself.
	// Ordinary messages go through UI.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Interrupt is closed when the user first asks to stop: running actions end
	// after their current step and clean up. Asking again cancels the context.
	// Nil never closes.
	Interrupt <-chan struct{}
	// StopSafely is called before a command that StopsSafely runs. Nil when
	// nothing handles signals.
	StopSafely func()
	// PluginTypes are the provisioner and synced folder types of the installed
	// plugins, which a project may name.
	PluginTypes config.PluginTypes

	expanded []string // aliases expanded to reach this command
	// describe takes the options when the help is asked for, instead of printing
	// them.
	describe func(*pflag.FlagSet)
}

// ErrInvalidOptions reports a command line that could not be parsed.
var ErrInvalidOptions = apperr.New(apperr.CodeInvalidOptions,
	"An invalid option was specified. The help for this command\nis available below.\n\n%{help}").
	WithClass("Vagrant::Errors::CLIInvalidOptions")

// Parse parses the command's flags, which may come before or after arguments.
// "-h" and "--help" print the help and set done; the command then returns 0.
// usage is the banner, such as "Usage: vgo install <tool> [options]".
func (inv *Invocation) Parse(fs *pflag.FlagSet, usage string) (args []string, done bool, err error) {
	help := usage
	fs.BoolP("help", "h", false, "Print this help")
	if flags := strings.TrimRight(fs.FlagUsages(), "\n"); flags != "" {
		help += "\n\nOptions:\n\n" + flags
	}
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	if err := fs.Parse(inv.Args); err != nil && !errors.Is(err, pflag.ErrHelp) {
		return nil, false, ErrInvalidOptions.With("help", help)
	}
	if h, _ := fs.GetBool("help"); h {
		if inv.describe != nil {
			inv.describe(fs)
			return nil, true, nil
		}
		inv.UI.Output(help)
		return nil, true, nil
	}
	return fs.Args(), false, nil
}

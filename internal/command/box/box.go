// Package box implements "vgo box".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package box

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	store "github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/download"
	"github.com/NoobforAl/vgo/internal/state"
)

const usage = `Usage: vgo box <subcommand> [<args>]

Available subcommands:
     add
     list
     outdated
     prune
     remove
     repackage
     update

For help on any individual subcommand run "vgo box <subcommand> -h"`

var errChecksumPair = apperr.New(cli.ErrInvalidOptions.Code,
	"--checksum and --checksum-type go together. A checksum can also be written as type:value.")

// Command returns "vgo box".
func Command() cli.Command {
	return cli.Command{
		Name:     "box",
		Synopsis: "manages boxes: installation, removal, etc.",
		Primary:  true,
		Run:      run,
	}
}

var subcommands = map[string]func(context.Context, *session) (int, error){
	"add":       add,
	"list":      list,
	"outdated":  outdated,
	"prune":     prune,
	"remove":    remove,
	"repackage": repackage,
	"update":    update,
}

// session is one run of one subcommand.
type session struct {
	inv   *cli.Invocation
	home  *state.Home
	store *store.Store
}

func run(ctx context.Context, inv *cli.Invocation) (int, error) {
	if len(inv.Args) == 0 || inv.Args[0] == "-h" || inv.Args[0] == "--help" {
		inv.UI.Output(usage)
		return 0, nil
	}
	sub, ok := subcommands[inv.Args[0]]
	if !ok {
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}
	home, err := state.NewHome(inv.Platform)
	if err != nil {
		return 1, err //nolint:wrapcheck // already names the directory
	}
	manager := download.New(download.Options{
		Dir:      filepath.Join(home.Dir(), downloadDir),
		Progress: inv.Progress,
		Notify:   inv.UI.Warn,
	})
	rest := *inv
	rest.Args = inv.Args[1:]
	return sub(ctx, &session{
		inv:  &rest,
		home: home,
		store: store.New(store.Options{
			Home: home, Platform: inv.Platform, Fetcher: manager, Progress: inv.Progress,
		}),
	})
}

// downloadDir is where downloads are kept, as "vgo download" expects.
const downloadDir = "tmp"

// parse parses the options of a subcommand. done is true when help was shown.
func (s *session) parse(fs *pflag.FlagSet, banner string) (args []string, done bool, err error) {
	args, done, err = s.inv.Parse(fs, "Usage: vgo box "+banner)
	if err != nil {
		return nil, false, err //nolint:wrapcheck // already a message for the user
	}
	return args, done, nil
}

func invalid(banner string) error {
	return cli.ErrInvalidOptions.With("help", "Usage: vgo box "+banner)
}

// prepare makes the download directory, after checking that vgo owns the home.
// It must run before anything is downloaded.
func (s *session) prepare() error {
	if _, err := s.home.Ensure(downloadDir); err != nil {
		return err //nolint:wrapcheck // already names the directory
	}
	return nil
}

// tlsFlags adds the download options shared by several subcommands.
func tlsFlags(fs *pflag.FlagSet) *download.TLS {
	t := &download.TLS{}
	fs.BoolVar(&t.Insecure, "insecure", false, "Do not validate SSL certificates")
	fs.StringVar(&t.CACert, "cacert", "", "CA certificate for SSL download")
	fs.StringVar(&t.CAPath, "capath", "", "CA certificate directory for SSL download")
	fs.StringVar(&t.ClientCert, "cert", "", "A client SSL cert, if needed")
	return t
}

// confirm asks whether to go on although the disk looks too small (ADR-028).
func (s *session) confirm(ignore bool) func(context.Context, store.Shortage) (bool, error) {
	ui := s.inv.UI
	return func(_ context.Context, short store.Shortage) (bool, error) {
		ui.Warn(fmt.Sprintf("Warning: not enough free disk space to %s: about %s needed, %s free at %s.",
			short.Action, size(short.Need), size(short.Free), short.Path))
		switch {
		case ignore:
			ui.Warn("Continuing because of --ignore-disk-space.")
			return true, nil
		case !ui.Interactive():
			ui.Warn("Free some space, or pass --ignore-disk-space to continue anyway.")
			return false, nil
		}
		answer, err := ui.Ask("Continue anyway? [y/N] ")
		if err != nil {
			return false, fmt.Errorf("ask about disk space: %w", err)
		}
		return yes(answer), nil
	}
}

func yes(answer string) bool {
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes"
}

func size(n uint64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
}

// describe names one installed box in a message.
func describe(b store.Box) string {
	text := fmt.Sprintf("'%s' (v%s) with provider '%s'", b.Name, b.Version, b.Provider)
	if b.Architecture != "" {
		text += " and architecture '" + b.Architecture + "'"
	}
	return text
}

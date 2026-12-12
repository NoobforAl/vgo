// Package globalstatus implements "vgo global-status".
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package globalstatus

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/state"
)

const usage = "Usage: vgo global-status"

const (
	none   = "There are no active vgo environments on this computer!"
	footer = "The above shows information about all known vgo environments\n" +
		"on this machine. This data is cached and may not be completely\n" +
		"up-to-date (use \"vgo global-status --prune\" to prune invalid\n" +
		"entries). To interact with any of the machines, you can go to that\n" +
		"directory and run vgo, or you can use the ID directly with\n" +
		"vgo commands from any directory. For example:\n" +
		"\"vgo destroy 1a2b3c4d\""
)

// shownID is how much of an ID is shown: enough to name a machine with.
const shownID = 7

// columns are the headers of the table and their smallest widths.
var columns = []struct {
	header string
	width  int
}{{"id", 8}, {"name", 6}, {"provider", 8}, {"state", 6}, {"directory", 35}}

// Command returns "vgo global-status". The registry is for --prune, which asks
// the providers whether the machines still exist.
func Command(registry core.Registry) cli.Command {
	return cli.Command{
		Name:     "global-status",
		Synopsis: "outputs status vgo environments for this user",
		Primary:  true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			return run(ctx, inv, registry)
		},
	}
}

func run(ctx context.Context, inv *cli.Invocation, registry core.Registry) (int, error) {
	fs := pflag.NewFlagSet("global-status", pflag.ContinueOnError)
	invalid := fs.Bool("prune", false, "Prune invalid entries.")
	args, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	if len(args) > 0 {
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}
	home, err := state.NewHome(inv.Platform)
	if err != nil {
		return 1, err //nolint:wrapcheck // already names the directory
	}
	if *invalid {
		if err = prune(ctx, inv, registry, home.Index()); err != nil {
			return 1, err
		}
	}
	entries, err := home.Index().List()
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	show(inv, entries)
	return 0, nil
}

// row returns the values of an entry in the order of the columns.
func row(e state.Entry) []string {
	return []string{e.ID[:shownID], e.Name, e.Provider, e.State, e.ProjectDir}
}

func show(inv *cli.Invocation, entries []state.Entry) {
	inv.UI.Machine("metadata", "machine-count", strconv.Itoa(len(entries)))
	for _, e := range entries {
		u := inv.UI.Prefixed(e.Name)
		u.Machine("machine-id", e.ID[:shownID])
		u.Machine("provider-name", e.Provider)
		u.Machine("machine-home", e.ProjectDir)
		u.Machine("state", e.State)
	}

	widths := make([]int, len(columns))
	for i, c := range columns {
		widths[i] = c.width
	}
	for _, e := range entries {
		for i, value := range row(e) {
			widths[i] = max(widths[i], utf8.RuneCountInString(value))
		}
	}
	line := func(values []string) {
		var b strings.Builder
		for i, value := range values {
			fmt.Fprintf(&b, "%-*s ", widths[i], value)
		}
		inv.UI.Info(b.String())
	}
	headers := make([]string, len(columns))
	total := 0
	for i, c := range columns {
		headers[i] = c.header
		total += widths[i] + 1
	}
	line(headers)
	inv.UI.Info(strings.Repeat("-", total))
	if len(entries) == 0 {
		inv.UI.Info(none)
		return
	}
	for _, e := range entries {
		line(row(e))
	}
	inv.UI.Info(" \n" + footer)
}

// Package download implements "vgo download".
package download

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	manager "github.com/NoobforAl/vgo/internal/download"
	"github.com/NoobforAl/vgo/internal/state"
)

const usage = `Usage: vgo download <subcommand>

Subcommands:
     list           unfinished downloads and how far they got
     resume [id]    continue one, the latest if no id is given
     clean          delete partial and left over files`

// record is the machine-readable record: id, bytes done, size (0 if unknown)
// and URL.
const record = "download"

// tmpDir is the directory of the home that holds downloads.
const tmpDir = "tmp"

// Command returns "vgo download".
func Command() cli.Command {
	return cli.Command{
		Name:     "download",
		Synopsis: "lists, resumes and cleans downloads",
		Primary:  true,
		Run:      run,
	}
}

func run(ctx context.Context, inv *cli.Invocation) (int, error) {
	args, done, err := inv.Parse(pflag.NewFlagSet("download", pflag.ContinueOnError), usage)
	if err != nil {
		return 1, err
	}
	if done {
		return 0, nil
	}
	switch {
	case len(args) == 1 && args[0] == "list":
		err = list(inv)
	case (len(args) == 1 || len(args) == 2) && args[0] == "resume":
		id := ""
		if len(args) == 2 {
			id = args[1]
		}
		err = resume(ctx, inv, id)
	case len(args) == 1 && args[0] == "clean":
		err = clean(inv)
	default:
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

// open returns the manager of the home. It creates nothing: exists says whether
// there is a download directory yet, and write prepares one that is about to be
// changed.
func open(inv *cli.Invocation, write bool) (m *manager.Manager, exists bool, err error) {
	home, err := state.NewHome(inv.Platform)
	if err != nil {
		return nil, false, err //nolint:wrapcheck // already names the directory
	}
	if err = home.Check(); err != nil {
		return nil, false, err //nolint:wrapcheck // already names the directory
	}
	dir := filepath.Join(home.Dir(), tmpDir)
	_, err = os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, false, manager.ErrStorage.With("path", dir).Wrap(err)
	default:
		exists = true
		if write {
			if dir, err = home.Ensure(tmpDir); err != nil {
				return nil, false, err //nolint:wrapcheck // already names the directory
			}
		}
	}
	return manager.New(manager.Options{
		Dir:       dir,
		Progress:  inv.Progress,
		Notify:    inv.UI.Warn,
		UserAgent: "vgo/" + inv.Version,
	}), exists, nil
}

func list(inv *cli.Invocation) error {
	m, _, err := open(inv, false)
	if err != nil {
		return err
	}
	partials, err := m.List()
	if err != nil {
		return err //nolint:wrapcheck // already a message for the user
	}
	if len(partials) == 0 {
		inv.UI.Info("There are no unfinished downloads.")
		return nil
	}
	var b strings.Builder
	b.WriteString("Unfinished downloads, the latest first:\n")
	for _, p := range partials {
		address := p.URL
		if address == "" {
			address = "(unknown URL)"
		}
		fmt.Fprintf(&b, "\n%s  %s  %s\n    %s\n", p.ID, p.Updated.Format("2006-01-02 15:04"), progress(p), address)
		switch {
		case p.Active:
			b.WriteString("    being downloaded now\n")
		case p.NotResumable != "":
			b.WriteString("    cannot be resumed here: " + p.NotResumable + "\n")
		}
		inv.UI.Machine(record, p.ID, strconv.FormatInt(p.Done, 10), strconv.FormatInt(p.Size, 10), p.URL)
	}
	inv.UI.Output(strings.TrimRight(b.String(), "\n"))
	return nil
}

// progress says how far a download got.
func progress(p manager.Partial) string {
	if p.Size <= 0 {
		return amount(p.Done) + " of an unknown size"
	}
	return fmt.Sprintf("%s of %s (%d%%)", amount(p.Done), amount(p.Size), int(100*float64(p.Done)/float64(p.Size)))
}

func amount(n int64) string {
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

func resume(ctx context.Context, inv *cli.Invocation, id string) error {
	m, _, err := open(inv, true)
	if err != nil {
		return err
	}
	result, err := m.Resume(ctx, id)
	if err != nil {
		return err //nolint:wrapcheck // already a message for the user
	}
	inv.UI.Success(fmt.Sprintf("Downloaded %s to %s\nRun the command that needed it again to use it.",
		amount(result.Size), result.Path))
	return nil
}

func clean(inv *cli.Invocation) error {
	m, exists, err := open(inv, true)
	if err != nil {
		return err
	}
	var done manager.Cleaned
	if exists {
		if done, err = m.Clean(0); err != nil {
			return err //nolint:wrapcheck // already a message for the user
		}
	}
	if done.Removed == 0 && done.Busy == 0 {
		inv.UI.Info("There is nothing to clean.")
		return nil
	}
	inv.UI.Success(fmt.Sprintf("Removed %d download(s), %s.", done.Removed, amount(done.Bytes)))
	if done.Busy > 0 {
		inv.UI.Warn(fmt.Sprintf("Left %d download(s) that are in use.", done.Busy))
	}
	return nil
}

// Package rsyncauto implements "vgo rsync-auto". It looks for changes by
// reading the folders again and again.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package rsyncauto

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/syncedfolder"
)

const usage = "Usage: vgo rsync-auto [vm-name]"

const (
	newFolders = "New synced folders were added to the Vagrantfile since the machine\n" +
		"was booted. If these new synced folders are backed by rsync,\n" +
		"they won't be automatically synced until the machine is booted again."
	noPaths = "There are no paths to watch! This is either because you have no\n" +
		"synced folders using rsync, or any rsync synced folders you have\n" +
		"have specified `rsync_auto` to be false."
	rsyncFailed = "There was an error while executing rsync. The error is shown below.\n" +
		"This may not be critical since rsync sometimes fails, but if this message\n" +
		"repeats, then please fix the issue:\n\n"
	postFailed = "There was an error while executing the rsync post command. This error is\n" +
		"shown below. This may not be critical but if this message repeats please\n" +
		"fix the issue:\n\n"
	notReady = "Failed to connect to remote machine. This is usually caused by the\n" +
		"machine rebooting or being halted. Please make sure the machine is\n" +
		"running, and modify a file to try again."
	replaced = "The machine was destroyed since rsync-auto started. Run\n" +
		"`vgo rsync-auto` again to sync to a new one."
)

// interval is the time between two looks at the folders.
const interval = time.Second

// Command returns "vgo rsync-auto". connect and detect are how a machine is
// reached.
func Command(registry core.Registry, connect project.Connector, detect project.GuestDetector) cli.Command {
	return command(registry, connect, detect, interval)
}

func command(registry core.Registry, connect project.Connector, detect project.GuestDetector,
	every time.Duration,
) cli.Command {
	return cli.Command{
		Name:        "rsync-auto",
		Synopsis:    "syncs rsync synced folders automatically when files change",
		StopsSafely: true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			w := &watcher{inv: inv, connect: connect, detect: detect, every: every}
			return w.run(ctx, registry)
		},
	}
}

type watcher struct {
	inv     *cli.Invocation
	connect project.Connector
	detect  project.GuestDetector
	every   time.Duration
	chown   *project.Choice
}

// machine is one machine and the folders that are watched for it.
type machine struct {
	m       *core.Machine
	host    platform.Platform // as the project of the machine sees it
	rsync   *syncedfolder.Rsync
	comm    core.Communicator
	folders []syncedfolder.RsyncFolder
}

// watched is one folder of one machine.
type watched struct {
	machine *machine
	folder  syncedfolder.RsyncFolder
}

func (w *watcher) run(ctx context.Context, registry core.Registry) (code int, err error) {
	fs := pflag.NewFlagSet("rsync-auto", pflag.ContinueOnError)
	poll := project.Negatable(fs, "poll", true, "Force polling filesystem (vgo always polls)")
	w.chown = project.Negatable(fs, "rsync-chown", false, "Use rsync to modify ownership")
	names, done, err := w.inv.Parse(fs, usage)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if done {
		return 0, nil
	}
	if !poll.Value {
		return 1, project.ErrFlagUnsupported.With("flag", "--no-poll").
			With("reason", "vgo only finds changes by polling")
	}
	sel, err := project.Select(ctx, w.inv, registry, names, core.TargetOptions{})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}

	var all []*machine
	defer func() {
		for _, m := range all {
			if closeErr := m.comm.Close(); closeErr != nil {
				w.inv.UI.Warn("Closing the connection to a machine: " + closeErr.Error())
			}
		}
	}()
	paths := map[string][]watched{}
	for _, m := range sel.Machines {
		prepared, err := w.prepare(ctx, m, sel.Platform(m))
		if err != nil {
			return 1, err
		}
		if prepared == nil {
			continue
		}
		all = append(all, prepared)
		for _, f := range prepared.folders {
			if f.Auto {
				paths[f.HostPath] = append(paths[f.HostPath], watched{prepared, f})
			}
		}
	}
	if len(paths) == 0 {
		w.inv.UI.Info(noPaths)
		return 1, nil
	}
	w.watch(ctx, paths)
	return 0, nil
}

func (w *watcher) options(host platform.Platform) syncedfolder.Options {
	return syncedfolder.Options{Platform: host, Runner: w.inv.Runner}
}

// prepare finds the folders of a machine and copies them once, if it is up. It
// returns nil for a machine with nothing to copy.
func (w *watcher) prepare(ctx context.Context, m *core.Machine, host platform.Platform) (*machine, error) {
	st, err := m.State(ctx)
	if err != nil || st.ID == core.StateNotCreated {
		return nil, err //nolint:wrapcheck // already names the machine
	}
	folders, err := w.folders(m, host)
	if err != nil || len(folders) == 0 {
		return nil, err
	}
	comm, err := project.Connect(w.inv, m, w.connect)
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the machine
	}
	out := &machine{
		m: m, host: host, comm: comm, folders: folders,
		rsync: syncedfolder.NewRsync(w.options(host)),
	}
	if st.ID != project.Running {
		return out, nil
	}
	m.UI().Info("Doing an initial rsync...")
	for _, f := range folders {
		if err := w.sync(ctx, watched{out, f}); err != nil {
			return nil, errors.Join(err, comm.Close())
		}
	}
	return out, nil
}

// folders returns the folders of the last boot that the configuration still
// names.
func (w *watcher) folders(m *core.Machine, host platform.Platform) ([]syncedfolder.RsyncFolder, error) {
	cached, err := syncedfolder.Remembered(m)
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the machine
	}
	configured, err := syncedfolder.Configured(w.options(host), m)
	if err != nil {
		return nil, err //nolint:wrapcheck // already a message for the user
	}
	if slices.ContainsFunc(configured, func(c syncedfolder.RsyncFolder) bool {
		return !slices.ContainsFunc(cached, func(f syncedfolder.RsyncFolder) bool { return f.ID == c.ID })
	}) {
		m.UI().Warn(newFolders)
	}
	var out []syncedfolder.RsyncFolder
	for _, f := range cached {
		if !slices.ContainsFunc(configured, func(c syncedfolder.RsyncFolder) bool { return c.HostPath == f.HostPath }) {
			m.UI().Info("Not syncing " + f.HostPath + " as it is no longer a synced folder of the Vagrantfile.")
			continue
		}
		if w.chown.Given {
			f.Ownership = w.chown.Value
		}
		out = append(out, f)
	}
	return out, nil
}

func (w *watcher) sync(ctx context.Context, v watched) error {
	target, err := project.FolderTarget(ctx, w.inv, v.machine.m, v.machine.comm, w.detect)
	if err != nil {
		return err //nolint:wrapcheck // already names the machine
	}
	return v.machine.rsync.Sync(ctx, target, v.folder) //nolint:wrapcheck // already a message for the user
}

// stopped says whether the user asked to stop.
func (w *watcher) stopped(ctx context.Context) bool {
	select {
	case <-w.inv.Interrupt:
		return true
	default:
		return ctx.Err() != nil
	}
}

// watch copies the folders of a path whenever something in it changed, until
// the user asks to stop.
func (w *watcher) watch(ctx context.Context, paths map[string][]watched) {
	sorted := slices.Sorted(maps.Keys(paths))
	skips := map[string]matcher{}
	seen := map[string]map[string]entry{}
	for _, path := range sorted {
		var each []matcher
		for _, v := range paths[path] {
			v.machine.m.UI().Info("Watching: " + path)
			dotfile, _ := state.DotfileName(v.machine.host)
			own := []string{state.DefaultDotfileName + "/", ".vagrant/", filepath.Base(dotfile) + "/"}
			each = append(each, ignored(own, v.folder.Exclude, v.folder.Args))
		}
		// A file is left out only when no machine wants it.
		skips[path] = func(rel string, dir bool) bool {
			return !slices.ContainsFunc(each, func(m matcher) bool { return !m(rel, dir) })
		}
		seen[path] = snapshot(path, skips[path])
	}

	tick := time.NewTicker(w.every)
	defer tick.Stop()
	for {
		select {
		case <-w.inv.Interrupt:
			return
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for _, path := range sorted {
			// Taken before the sync, so that a change made during it is seen
			// the next time.
			now := snapshot(path, skips[path])
			if maps.Equal(now, seen[path]) {
				continue
			}
			seen[path] = now
			for _, v := range paths[path] {
				if w.stopped(ctx) {
					return
				}
				w.changed(ctx, v)
			}
		}
	}
}

// changed copies a folder that changed. A failure is shown and does not end the
// watching.
func (w *watcher) changed(ctx context.Context, v watched) {
	m := v.machine.m
	id, err := m.Data().ID()
	if err != nil {
		m.UI().Error(rsyncFailed + err.Error())
		return
	}
	if id != m.ID() {
		m.UI().Error(replaced)
		return
	}
	st, err := m.State(ctx)
	if err != nil {
		m.UI().Error(rsyncFailed + err.Error())
		return
	}
	if st.ID != project.Running {
		m.UI().Error(notReady)
		return
	}
	switch err := w.sync(ctx, v); {
	case err == nil, ctx.Err() != nil:
	case errors.Is(err, syncedfolder.ErrRsyncPost):
		m.UI().Error(postFailed + err.Error())
	case errors.Is(err, project.ErrSSHNotReady):
		m.UI().Error(notReady)
	default:
		m.UI().Error(rsyncFailed + err.Error())
	}
}

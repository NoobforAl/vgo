// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package driver

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// noSnapshots is what VBoxManage says, with a failing status, when asked to
// list the snapshots of a machine that has none.
const noSnapshots = "does not have any snapshots"

// snapshotLine names one snapshot. The suffix says where in the tree it is, and
// parents are printed before their children. "CurrentSnapshotName" is not one.
var snapshotLine = regexp.MustCompile(`(?m)^SnapshotName(?:-\d+)*="(.*)"$`)

// Snapshots returns the names of the snapshots of the machine, parents before
// children.
func (d *Driver) Snapshots(ctx context.Context, uuid string) ([]string, error) {
	args := []string{"snapshot", uuid, "list", "--machinereadable"}
	for n := 1; ; n++ {
		res, err := d.runner.Run(ctx, d.command(args...))
		if err != nil {
			return nil, fmt.Errorf("run VBoxManage: %w", err)
		}
		if res.ExitCode != 0 && strings.Contains(string(res.Stdout)+string(res.Stderr), noSnapshots) {
			return nil, nil
		}
		err = d.check(args, res)
		if err == nil {
			var names []string
			for _, m := range snapshotLine.FindAllStringSubmatch(unixLines(string(res.Stdout)), -1) {
				names = append(names, m[1])
			}
			return names, nil
		}
		if n == attempts || !errors.Is(err, ErrCommand) || notFound(err) {
			return nil, err
		}
		if waitErr := d.wait(ctx, retryDelay); waitErr != nil {
			return nil, errors.Join(waitErr, err)
		}
	}
}

// TakeSnapshot keeps the machine as it is now under the name.
func (d *Driver) TakeSnapshot(ctx context.Context, uuid, name string) error {
	_, err := d.retry(ctx, "snapshot", uuid, "take", name)
	return err
}

// RestoreSnapshot puts a machine that is off back as the snapshot has it.
// report, when not nil, gets the percentage done.
func (d *Driver) RestoreSnapshot(ctx context.Context, uuid, name string, report func(int)) error {
	return d.changeSnapshot(ctx, report, uuid, "restore", name)
}

// DeleteSnapshot removes a snapshot; the machine stays as it is. report, when
// not nil, gets the percentage done.
func (d *Driver) DeleteSnapshot(ctx context.Context, uuid, name string, report func(int)) error {
	return d.changeSnapshot(ctx, report, uuid, "delete", name)
}

// changeSnapshot runs a snapshot command that shows its progress, again when
// VirtualBox was busy.
func (d *Driver) changeSnapshot(ctx context.Context, report func(int), uuid, verb, name string) error {
	if !ValidID(uuid) {
		return ErrInvalidID.With("uuid", strconv.Quote(uuid))
	}
	for n := 1; ; n++ {
		// There is no reading phase to skip, as there is before an import.
		progress := &progressWriter{report: report, importing: true}
		err := d.stream(ctx, progress, "snapshot", uuid, verb, name)
		if err == nil || n == attempts || !errors.Is(err, ErrCommand) || notFound(err) {
			return err
		}
		if waitErr := d.wait(ctx, retryDelay); waitErr != nil {
			return errors.Join(waitErr, err)
		}
	}
}

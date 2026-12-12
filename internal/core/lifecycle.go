// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import (
	"context"

	"github.com/NoobforAl/vgo/internal/action"
)

// The provider actions "reload", "suspend", "resume", "snapshot_save",
// "snapshot_restore", "snapshot_delete" and "package" carry out the commands of
// the same names. "reload" and "resume" read ProvisionKey, "reload" also
// ForceHaltKey, and the snapshot actions SnapshotKey.

// SnapshotRequest is the snapshot a snapshot action is about.
type SnapshotRequest struct {
	Name string
	// NoStart leaves the machine off after a restore.
	NoStart bool
	// Delete removes the snapshot once it was restored, as "snapshot pop" does.
	Delete bool
}

// SnapshotKey carries the SnapshotRequest of a snapshot action.
var SnapshotKey = action.NewKey[SnapshotRequest]()

// Snapshotter is a Provider that keeps snapshots.
type Snapshotter interface {
	// Snapshots returns the names of the snapshots of the machine, parents
	// before children. A machine that does not exist has none.
	Snapshots(ctx context.Context) ([]string, error)
}

// ForwardedPort is a port of the host that reaches one of the machine.
type ForwardedPort struct {
	Guest, Host int
}

// PortLister is a Provider that can say which ports it forwards.
type PortLister interface {
	// ForwardedPorts returns the forwarded ports of the machine. A machine that
	// does not exist has none.
	ForwardedPorts(ctx context.Context) ([]ForwardedPort, error)
}

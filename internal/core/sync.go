// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import "context"

// Share is a host directory the provider exposes to its machine.
type Share struct {
	Name     string
	HostPath string // absolute
	// SymlinksCreate lets the guest make links in the share.
	SymlinksCreate bool
}

// SharedFolderHost is a provider's side of its own kind of synced folder. The
// machine is off when it is called.
type SharedFolderHost interface {
	// SetShares replaces the shares vgo made before with these.
	SetShares(ctx context.Context, shares []Share) error
}

// Folders carries out the synced folders of a machine.
type Folders interface {
	// Check reports what cannot be done, before anything is created or changed.
	Check(m MachineContext) error
	// Prepare runs while the machine is off.
	Prepare(ctx context.Context, m MachineContext, host SharedFolderHost) error
	// Enable runs once the guest answers. It may run again after a reboot.
	Enable(ctx context.Context, t FolderTarget) error
}

// FolderTarget is the running machine whose folders are being set up.
type FolderTarget struct {
	Machine      MachineContext
	Communicator Communicator
	Guest        Guest
	// SSH is how to reach the machine, for programs such as rsync.
	SSH *SSHInfo
}

// ProvisionMode is whether provisioners run.
type ProvisionMode int

// The modes. ProvisionAuto runs them when the machine is new, and those with
// run "always" every time.
const (
	ProvisionAuto     ProvisionMode = iota
	ProvisionForced                 // --provision
	ProvisionDisabled               // --no-provision
)

// ProvisionRequest is what the user asked about provisioning. The zero value is
// the default behaviour.
type ProvisionRequest struct {
	Mode ProvisionMode
	// Only holds the names or types of --provision-with. Not empty, it also
	// forces them to run.
	Only []string
}

// ProvisionTarget is the machine being provisioned.
type ProvisionTarget struct {
	Machine      MachineContext
	Communicator Communicator
	Guest        Guest
	// AfterReboot puts back what a reboot undoes, such as mounts. It is called
	// once the machine answers again.
	AfterReboot func(ctx context.Context) error
}

// Provisioning runs the provisioners of a machine.
type Provisioning interface {
	// Check reports what cannot be done, before anything is created or changed.
	// It may start the programs of plugins, which ctx ends.
	Check(ctx context.Context, m MachineContext, req ProvisionRequest) error
	// Run remembers, in the machine's data, that a new machine was provisioned.
	Run(ctx context.Context, t ProvisionTarget, req ProvisionRequest) error
}

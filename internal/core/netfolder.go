// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import (
	"context"

	"github.com/NoobforAl/vgo/internal/secrets"
)

// NFSAddresses is where the two sides of an NFS folder find each other.
type NFSAddresses struct {
	// Host is the address of this computer that the machine reaches
	// (Vagrant's nfs_host_ip).
	Host string
	// Machine holds the addresses the machine comes from (nfs_machine_ip). The
	// folders are opened to them and to no other.
	Machine []string
}

// NFSProvider is a Provider whose machines can have folders over NFS. Without it
// they are refused.
type NFSProvider interface {
	// CheckNFS says why the configuration gives the machine no network NFS
	// could use, or nil. The machine may not exist yet.
	CheckNFS() error
	// NFSAddresses is asked while the machine runs.
	NFSAddresses(ctx context.Context) (NFSAddresses, error)
}

// NFSMount is a directory a computer exports.
type NFSMount struct {
	Host      string // an address
	HostPath  string
	GuestPath string
	Options   []string
}

// NFSMounter is a Guest that mounts folders over NFS.
type NFSMounter interface {
	// InstallNFS installs what mounting needs, if it is missing.
	InstallNFS(ctx context.Context, c Communicator) error
	// MountNFS creates the guest directory and mounts there.
	MountNFS(ctx context.Context, c Communicator, m NFSMount) error
}

// SMBMount is a share of a computer.
type SMBMount struct {
	Host      string // an address or a name
	Share     string
	GuestPath string
	Owner     string // empty: the login user
	Group     string // empty: the login user's group
	Username  string
	Domain    string
	Password  *secrets.Secret
	Options   []string
}

// SMBMounter is a Guest that mounts folders over SMB.
type SMBMounter interface {
	// InstallSMB installs what mounting needs, if it is missing.
	InstallSMB(ctx context.Context, c Communicator) error
	// ReachableHost returns the first of the addresses that answers the
	// machine, or "".
	ReachableHost(ctx context.Context, c Communicator, addresses []string) (string, error)
	// MountSMB creates the guest directory and mounts there. The password is in
	// the machine only while it mounts, in a file only its superuser reads.
	MountSMB(ctx context.Context, c Communicator, m SMBMount) error
}

// FolderCleaner is a Folders that leaves something on this computer, such as
// exports and shares.
type FolderCleaner interface {
	// Cleanup takes away what was set up for the machine, which still has its ID
	// and its data.
	Cleanup(ctx context.Context, m MachineContext) error
}

// CleanFolders is called by a provider before it deletes a machine. When it
// fails the machine must stay, because nothing would remember what is left.
func CleanFolders(ctx context.Context, f Folders, m MachineContext) error {
	if cleaner, ok := f.(FolderCleaner); ok {
		return cleaner.Cleanup(ctx, m)
	}
	return nil
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import "context"

// What a Guest may be able to do besides what every one does. A command that
// needs a missing one says the guest is not supported for it.

// HostnameSetter names the system.
type HostnameSetter interface {
	// SetHostname changes nothing when the name is already set.
	SetHostname(ctx context.Context, c Communicator, hostname string) error
}

// GuestNetwork is one network interface to set up inside a guest.
type GuestNetwork struct {
	// Interface counts the machine's network adapters from 0 in the order of
	// their slots; 0 is the NAT adapter vgo connects through.
	Interface int
	// MAC is the adapter's address, twelve hexadecimal digits in lower case.
	MAC  string
	DHCP bool
	// IP and Netmask are set for a static IPv4 address, IP and Prefix for a
	// static IPv6 one.
	IP      string
	Netmask string
	IPv6    bool
	Prefix  int
	// AutoConfig false: leave the interface alone (auto_config).
	AutoConfig bool
}

// NetworkConfigurer brings up the interfaces of private and public networks.
type NetworkConfigurer interface {
	// ConfigureNetworks replaces what an earlier run of it wrote.
	ConfigureNetworks(ctx context.Context, c Communicator, networks []GuestNetwork) error
}

// SharedMount is a shared directory the provider offers under Name.
type SharedMount struct {
	Name      string
	GuestPath string
	Owner     string // empty: the login user
	Group     string // empty: the login user's group
	Options   []string
}

// SharedFolderMounter mounts the provider's shared directories.
type SharedFolderMounter interface {
	// MountSharedFolder creates the guest directory and mounts the share there,
	// again if something else is mounted on it.
	MountSharedFolder(ctx context.Context, c Communicator, m SharedMount) error
}

// RsyncPreparer makes a guest ready to receive files by rsync.
type RsyncPreparer interface {
	// PrepareRsync installs rsync if it is missing and creates guestPath, owned
	// by the login user.
	PrepareRsync(ctx context.Context, c Communicator, guestPath string) error
}

// RsyncRemote is for a guest whose rsync is not started with "sudo rsync".
type RsyncRemote interface {
	// RsyncCommand is the command line of rsync in the guest.
	RsyncCommand() string
	// RsyncOwner returns the communicator that gives the copied files to their
	// owner, or nil when they stay the login user's.
	RsyncOwner(c Communicator) Communicator
}

// Rebooter restarts the system.
type Rebooter interface {
	// Reboot asks for a restart and returns once the old system has gone down
	// or stopped answering. The caller then waits for the new one.
	Reboot(ctx context.Context, c Communicator) error
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

import "github.com/NoobforAl/vgo/internal/apperr"

// Errors to compare with errors.Is. The errors of VBoxManage itself are in the
// driver package.
var (
	// ErrUnsupported: the configuration asks for something vgo does not do yet.
	ErrUnsupported = apperr.New(apperr.CodeNotImplemented,
		"The VirtualBox provider of vgo does not implement these settings yet. Nothing was\n"+
			"changed. Remove them and try again:\n\n%{settings}")
	ErrNetworkInvalid = apperr.New("network_invalid",
		"A network of the configuration cannot be used:\n\n%{reason}")
	ErrNetworkAddressInvalid = vagrantError("network_address_invalid", "NetworkAddressInvalid",
		"Network settings specified in your Vagrantfile define an invalid\n"+
			"IP address. Please review the error message below and update your\n"+
			"Vagrantfile network settings:\n\n"+
			"  Address: %{address}\n  Netmask: %{mask}\n  Error: %{error}")
	ErrNetworkSlots = vagrantError("virtualbox_no_room_for_high_level_network", "VirtualBoxNoRoomForHighLevelNetwork",
		"There is no available slots on the VirtualBox VM for the configured\n"+
			"high-level network interfaces. \"private_network\" and \"public_network\"\n"+
			"network configurations consume a single network adapter slot on the\n"+
			"VirtualBox VM. VirtualBox limits the number of slots to 8, and it\n"+
			"appears that every slot is in use. Please lower the number of used\n"+
			"network adapters.")
	ErrNetworkNotFound = vagrantError("network_not_found", "NetworkNotFound",
		"The specified host network could not be found: '%{name}.'\n"+
			"If the name specification is removed, vgo will create a new\n"+
			"host only network for you. Alternatively, please create the\n"+
			"specified network manually.")
	ErrNetworkCollision = vagrantError("network_collision", "NetworkCollision",
		"The specified host network collides with a non-hostonly network!\n"+
			"This will cause your specified IP to be inaccessible. Please change\n"+
			"the IP or name of your host only network so that it no longer matches that of\n"+
			"a bridged or non-hostonly network.\n\n"+
			"Bridged Network Address: '%{netaddr}'\n"+
			"Host-only Network '%{interface_name}': '%{that_netaddr}'")
	ErrNetworkDHCPAttached = vagrantError("network_dhcp_already_attached", "NetworkDHCPAlreadyAttached",
		"A host only network interface you're attempting to configure via DHCP\n"+
			"already has a DHCP server that cannot be used: %{reason}.\n\n"+
			"Adapter: %{adapter}\nServes: %{lower} to %{upper}\n\n"+
			"vgo does not change or remove a DHCP server that is there. Use a network\n"+
			"that matches it, or change the server in VirtualBox yourself.")
	ErrHostOnlyCreate = apperr.New("virtualbox_hostonly_create",
		"vgo could not create a host-only network. On Windows this needs\n"+
			"administrator rights: allow the request of VirtualBox, run vgo as an\n"+
			"administrator, or create the adapter with the address %{ip} and netmask\n"+
			"%{netmask} yourself in VirtualBox (File, Tools, Network Manager)")
	ErrHostSubnet = vagrantError("virtualbox_invalid_host_subnet", "VirtualBoxInvalidHostSubnet",
		"The IP address configured for the host-only network is not within the\n"+
			"allowed ranges. Please update the address used to be within the allowed\n"+
			"ranges and run the command again.\n\n"+
			"  Address: %{address}\n  Ranges: %{ranges}\n\n"+
			"Valid ranges can be modified in the /etc/vbox/networks.conf file. For\n"+
			"more information including valid format see:\n\n"+
			"  https://www.virtualbox.org/manual/ch06.html#network_hostonly")
	ErrBridge = apperr.New("network_bridge", "The public network cannot be bridged: %{reason}.")
	// ErrGuestUnknown: something must be done in a guest that was not detected.
	ErrGuestUnknown = apperr.New("guest_not_detected",
		"vgo cannot %{what}: it could not detect the guest system of the machine")
	ErrGuestCapability = apperr.New("guest_capability_unsupported",
		"The guest '%{guest}' does not support %{what} yet.")
	ErrShareInvalid = apperr.New("synced_folder_share_invalid",
		"VirtualBox cannot share the folder %{name}: %{reason}.")
	ErrBoxNoOVF = apperr.New("box_no_ovf",
		"The box '%{name}' has no box.ovf file, so VirtualBox cannot import it.")
	ErrImportFailure = vagrantError("vm_import_failure", "VMImportFailure",
		"The VM import failed! VirtualBox reported success but has no machine named\n"+
			"'%{name}'. Try running `VBoxManage import` on the box file manually.")
	ErrCloneFailure = vagrantError("vm_clone_failure", "VMCloneFailure",
		"Creation of the linked clone failed. VirtualBox reported success but has no\n"+
			"machine named '%{name}'.")
	ErrHasClones = apperr.New("virtualbox_has_clones",
		"The machine was not deleted: these virtual machines are linked clones of it and\n"+
			"would break without its disks:\n\n%{clones}\n\nDelete them first.")
	ErrNameExists = vagrantError("vm_name_exists", "VMNameExists",
		"A VirtualBox machine with the name '%{name}' already exists.\n"+
			"Please use another name or delete the machine with the existing\n"+
			"name, and try again.")
	ErrInaccessible = vagrantError("vm_inaccessible", "VMInaccessible",
		"Your VM has become \"inaccessible.\" Unfortunately, this is a critical error\n"+
			"with VirtualBox that vgo can not cleanly recover from. Please open VirtualBox\n"+
			"and clear out your inaccessible virtual machines or find a way to fix\n"+
			"them.")
	ErrUserMismatch = vagrantError("virtualbox_user_mismatch", "VirtualBoxUserMismatch",
		"The VirtualBox VM was created with a user that doesn't match the\n"+
			"current user running vgo. VirtualBox requires that the same user\n"+
			"be used to manage the VM that was created. Please re-run vgo with\n"+
			"that user.\n\n"+
			"The UID used to create the VM was: %{original_uid}\nYour UID is: %{uid}")
	ErrCustomization = vagrantError("vm_customization_failed", "VMCustomizationFailed",
		"A customization command failed:\n\n%{command}\n\n"+
			"Please fix this customization and try again")
	ErrBootTimeout = vagrantError("vm_boot_timeout", "VMBootTimeout",
		"Timed out while waiting for the machine to boot. This means that\n"+
			"vgo was unable to communicate with the guest machine within\n"+
			"the configured (\"config.vm.boot_timeout\" value) time period.\n\n"+
			"If you look above, you should be able to see the error(s) that\n"+
			"vgo had when attempting to connect to the machine.")
	ErrBootBadState = vagrantError("vm_boot_bad_state", "VMBootBadState",
		"The guest machine entered an invalid state while waiting for it\n"+
			"to boot. Valid states are '%{valid}'. The machine is in the\n"+
			"'%{invalid}' state. Please verify everything is configured\n"+
			"properly and try again.")
	ErrPortCollision = vagrantError("forward_port_collision", "ForwardPortCollision",
		"vgo cannot forward the specified ports on this VM, since they\n"+
			"would collide with some other application that is already listening\n"+
			"on these ports. The forwarded port to %{host_port} is already in use\n"+
			"on the host machine.\n\n"+
			"To fix this, modify your current project's Vagrantfile to use another\n"+
			"port. Example, where '1234' would be replaced by a unique host port:\n\n"+
			"  config.vm.network :forwarded_port, guest: %{guest_port}, host: 1234\n\n"+
			"Sometimes, vgo will attempt to auto-correct this for you. In this\n"+
			"case, it was unable to. Running \"vgo halt\" followed by \"vgo up\" lets\n"+
			"vgo attempt to auto-correct this upon booting.")
	ErrPortListEmpty = vagrantError("forward_port_autolist_empty", "ForwardPortAutolistEmpty",
		"vgo found a port collision for the specified port and virtual machine.\n"+
			"While this port was marked to be auto-corrected, the ports in the\n"+
			"auto-correction range are all also used.\n\n"+
			"VM: %{vm_name}\nForwarded port: %{guest_port} => %{host_port}")
	ErrPortInvalid = apperr.New("forward_port_invalid",
		"The forwarded port '%{id}' cannot be used: %{reason}.")
	ErrNoSSHPort = apperr.New("ssh_port_not_detected",
		"vgo could not determine the SSH port of the machine: it forwards no host\n"+
			"port to the guest port %{guest_port}. Run \"vgo halt\" and \"vgo up\", or set\n"+
			"config.ssh.host and config.ssh.port.")
	// ErrDiskSpace: the disk looks too small and the user did not go on.
	ErrDiskSpace = apperr.New("machine_disk_space",
		"Not enough free disk space at %{path}: about %{need} may be needed and %{free} is\n"+
			"free. Free some space, or pass --ignore-disk-space to continue anyway.")
	ErrNFSNoHostOnly = vagrantError("nfs_no_host_only_network", "NFSNoHostonlyNetwork",
		"NFS synced folders need a host-only network, in which this computer has an address\n"+
			"too. Add a private network to the machine, for example:\n\n"+
			"  config.vm.network \"private_network\", ip: \"192.168.56.10\"")
	ErrNFSNoAddress = vagrantError("nfs_no_address", "NFSNoGuestIP",
		"NFS synced folders need the addresses of this computer and of the machine: %{reason}.")
)

func vagrantError(code apperr.Code, class, message string) *apperr.Error {
	return apperr.New(code, message).WithClass("Vagrant::Errors::" + class)
}

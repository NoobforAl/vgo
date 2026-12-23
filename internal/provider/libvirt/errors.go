// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package libvirt

import "github.com/NoobforAl/vgo/internal/apperr"

// Why the provider cannot be used on this computer.
var (
	ErrLinuxOnly = apperr.New("libvirt_linux_required", "The libvirt provider only works on Linux.")
	ErrArch      = apperr.New("libvirt_architecture",
		"The libvirt provider of vgo only runs x86-64 machines on an x86-64 computer;\nthis one is %{arch}.")
	ErrNoVirsh = apperr.New("libvirt_virsh_required",
		"The libvirt provider needs the program virsh, which was not found on the PATH.\n"+
			"Install libvirt and QEMU with your package manager. On Debian and Ubuntu:\n\n"+
			"  sudo apt install libvirt-daemon-system libvirt-clients qemu-system-x86\n\n"+
			"On Fedora:\n\n  sudo dnf install libvirt-daemon-kvm libvirt-client")
	ErrNotAllowed = apperr.New("libvirt_access_denied",
		"vgo has no right to manage libvirt at %{uri}. Add your account to the group\n"+
			"of libvirt, then sign out and in again:\n\n  sudo usermod -aG libvirt \"$USER\"\n\n"+
			"libvirt said: %{message}")
	ErrNoConnection = apperr.New("libvirt_no_connection",
		"libvirt does not answer at %{uri}. Check that it is running:\n\n"+
			"  sudo systemctl enable --now libvirtd\n\nlibvirt said: %{message}")
	ErrURI = apperr.New("libvirt_uri",
		"LIBVIRT_DEFAULT_URI is %{uri}, and vgo only works with the system libvirt of\n"+
			"this computer: qemu:///system or qemu+unix:///system?socket=/path.")
	ErrNoKVM = apperr.New("libvirt_kvm_unavailable",
		"libvirt cannot use KVM on this computer. Turn CPU virtualisation on in the\n"+
			"firmware and check that /dev/kvm is there. Without KVM, QEMU can emulate the\n"+
			"machine, which is many times slower:\n\n  libvirt.driver = \"qemu\"\n\nlibvirt said: %{message}")
)

// Errors of the actions.
var (
	ErrVirsh = apperr.New("libvirt_command_failed", "The libvirt command \"virsh %{command}\" failed:\n\n%{message}")
	// ErrUnsupported: the configuration asks for something vgo does not do yet.
	ErrUnsupported = apperr.New(apperr.CodeNotImplemented,
		"The libvirt provider of vgo does not implement these settings yet. Nothing was\n"+
			"changed. Remove them and try again:\n\n%{settings}")
	ErrPool = apperr.New("libvirt_storage_pool",
		"vgo cannot use the libvirt storage pool '%{pool}': %{reason}.\n\n"+
			"\"virsh -c %{uri} pool-list --all\" shows the pools; libvirt.storage_pool_name\n"+
			"names another one. This makes the usual one:\n\n"+
			"  virsh -c %{uri} pool-define-as default dir --target /var/lib/libvirt/images\n"+
			"  virsh -c %{uri} pool-build default\n"+
			"  virsh -c %{uri} pool-start default\n"+
			"  virsh -c %{uri} pool-autostart default")
	ErrBoxInvalid = apperr.New("libvirt_box_invalid", "The box '%{name}' cannot be used with libvirt: %{reason}.")
	ErrNotOurs    = apperr.New("libvirt_not_ours",
		"vgo did not make the libvirt %{what} '%{name}', or it was changed since, so vgo\ndoes not touch it.")
	ErrNetworkInvalid   = apperr.New("libvirt_network_invalid", "A network of the machine cannot be set up: %{reason}.")
	ErrNetworkCollision = apperr.New("libvirt_network_collision",
		"The private network %{subnet} overlaps %{other}. Choose another address.")
	ErrNetworkInactive = apperr.New("libvirt_network_inactive",
		"The machine needs the libvirt network '%{name}', which is not vgo's and is not\n"+
			"active. Start it, then try again:\n\n  virsh -c %{uri} net-start %{name}")
	ErrDiskSpace = apperr.New("machine_disk_space",
		"Not enough free disk space at %{path}: about %{need} may be needed and %{free} is\n"+
			"free. Free some space, or pass --ignore-disk-space to continue anyway.")
	ErrBootTimeout = vagrantError("vm_boot_timeout", "VMBootTimeout",
		"Timed out while waiting for the machine to boot. This means that\n"+
			"vgo was unable to communicate with the guest machine within\n"+
			"the configured (\"config.vm.boot_timeout\" value) time period.%{hint}")
	ErrBootBadState = vagrantError("vm_boot_bad_state", "VMBootBadState",
		"The guest machine entered an invalid state while waiting for it\n"+
			"to boot. Valid states are '%{valid}'. The machine is in the\n"+
			"'%{invalid}' state.")
	ErrBusy = apperr.New("libvirt_machine_busy",
		"The machine is in the state '%{state}', in which this cannot be done. Wait a\n"+
			"moment, or look at it with virsh, and try again.")
	// ErrGuestUnknown: something must be done in a guest that was not detected.
	ErrGuestUnknown = apperr.New("guest_not_detected",
		"vgo cannot %{what}: it could not detect the guest system of the machine")
	ErrGuestCapability = apperr.New("guest_capability_unsupported",
		"The guest '%{guest}' does not support %{what} yet.")
	ErrSnapshotName = apperr.New("snapshot_name_required",
		"A snapshot needs a name of letters, digits, \"-\", \"_\" and \".\", which does not start\n"+
			"with a \".\": QEMU takes no other for a running machine.")
	ErrSnapshotSuspended = apperr.New("snapshot_machine_suspended",
		"The machine '%{name}' is suspended, and libvirt cannot take a snapshot of that.\n"+
			"Run `vgo resume` or `vgo halt` first.")
	ErrSnapshotNotFound = vagrantError("snapshot_not_found", "SnapshotNotFound",
		"The snapshot name `%{snapshot_name}` was not found for the\n"+
			"virtual machine `%{machine}`.")
	ErrNoMachine = vagrantError("vm_not_created", "VMNotCreatedError",
		"VM must be created before running this command. Run `vgo up` first.")
	ErrNotSuspended = apperr.New("vm_not_suspended",
		"The machine '%{name}' is not suspended: its state is '%{state}'. Run `vgo up`\n"+
			"to start it.")
	ErrPackage = apperr.New(apperr.CodeNotImplemented,
		"vgo cannot package a libvirt machine yet. Nothing was written. To make a box\n"+
			"by hand: turn the machine off, write its disk as one file with\n\n"+
			"  qemu-img convert -O qcow2 <disk> box.img\n\n"+
			"and put box.img and a metadata.json that holds\n"+
			"{\"provider\":\"libvirt\",\"format\":\"qcow2\",\"virtual_size\":<GB>} into a gzipped\n"+
			"tar file.")
)

// vagrantError keeps the class name Vagrant gives the error.
func vagrantError(code apperr.Code, class, message string) *apperr.Error {
	return apperr.New(code, message).WithClass("Vagrant::Errors::" + class)
}

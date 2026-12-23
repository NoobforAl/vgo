// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package hyperv

import "github.com/NoobforAl/vgo/internal/apperr"

// Why the provider cannot be used on this computer.
var (
	ErrWindowsOnly = pluginError("hyperv_windows_required", "WindowsRequired",
		"Hyper-V only runs on Windows.")
	ErrNoPowerShell = pluginError("hyperv_powershell_required", "PowerShellRequired",
		"The Hyper-V provider needs Windows PowerShell, and powershell.exe was not\n"+
			"found on the PATH. Add %SystemRoot%\\System32\\WindowsPowerShell\\v1.0 to it.")
	ErrNotEnabled = pluginError("hyperv_not_enabled", "PowerShellFeaturesDisabled",
		"Hyper-V or its PowerShell module is not enabled. In an administrator\n"+
			"PowerShell run the line below, then restart Windows:\n\n"+
			"  Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All\n\n"+
			"Windows Home editions do not include Hyper-V.")
	ErrServiceStopped = apperr.New("hyperv_service_stopped",
		"The service \"Hyper-V Virtual Machine Management\" (vmms) is not running\n"+
			"(it is %{status}). In an administrator PowerShell run:\n\n  Start-Service vmms")
	ErrNotAllowed = pluginError("hyperv_admin_required", "AdminRequired",
		"vgo has no right to manage Hyper-V. Either run your terminal as\n"+
			"administrator, or add your account to the \"Hyper-V Administrators\" group\n"+
			"once, from an administrator PowerShell, and then sign out and in again:\n\n"+
			"  Add-LocalGroupMember -SID S-1-5-32-578 -Member \"$env:USERDOMAIN\\$env:USERNAME\"")
)

// Errors of the actions.
var (
	ErrPowerShell = pluginError("hyperv_powershell_error", "PowerShellError",
		"A Hyper-V command of vgo (%{script}) failed:\n\n%{message}")
	// ErrUnsupported: the configuration asks for something vgo does not do yet.
	ErrUnsupported = apperr.New(apperr.CodeNotImplemented,
		"The Hyper-V provider of vgo does not implement these settings yet. Nothing was\n"+
			"changed. Remove them and try again:\n\n%{settings}")
	ErrNoSwitches = pluginError("hyperv_no_switches", "NoSwitches",
		"Hyper-V has no virtual switch, so the machine could not be reached. vgo does\n"+
			"not create switches: make one in Hyper-V Manager (Virtual Switch Manager)\n"+
			"and try again.")
	ErrSwitch = apperr.New("hyperv_switch",
		"vgo cannot choose a virtual switch: %{reason}. Name one in the Vagrantfile:\n\n"+
			"  config.vm.network \"public_network\", bridge: \"<name or ID>\"\n\n"+
			"The switches of this computer are:\n\n%{switches}")
	ErrBoxInvalid = pluginError("hyperv_box_invalid", "BoxInvalid",
		"The box '%{name}' cannot be imported into Hyper-V: %{reason}.")
	ErrLeftover = apperr.New("hyperv_leftover_files",
		"The directory below already holds files of a Hyper-V machine that vgo does\n"+
			"not know. vgo does not overwrite or delete them, because a machine may use\n"+
			"them. Check in Hyper-V Manager, then remove the directory:\n\n  %{path}")
	ErrSystemAccess = pluginError("hyperv_system_access", "SystemAccessRequired",
		"Hyper-V runs machines as SYSTEM, which has no full access to\n\n  %{path}\n\n"+
			"Give SYSTEM full control of the directory, or move the project.")
	ErrDiskSpace = apperr.New("machine_disk_space",
		"Not enough free disk space at %{path}: about %{need} may be needed and %{free} is\n"+
			"free. Free some space, or pass --ignore-disk-space to continue anyway.")
	ErrIPTimeout = pluginError("hyperv_ip_addr_timeout", "IPAddrTimeout",
		"Hyper-V did not report an IP address for the machine within %{seconds} seconds\n"+
			"(\"hyperv.ip_address_timeout\"). Check that its virtual switch has a DHCP\n"+
			"server, and that the box runs the Hyper-V integration services (in Linux\n"+
			"the package hyperv-daemons or linux-cloud-tools).")
	ErrBootTimeout = vagrantError("vm_boot_timeout", "VMBootTimeout",
		"Timed out while waiting for the machine to boot. This means that\n"+
			"vgo was unable to communicate with the guest machine within\n"+
			"the configured (\"config.vm.boot_timeout\" value) time period.")
	ErrBootBadState = vagrantError("vm_boot_bad_state", "VMBootBadState",
		"The guest machine entered an invalid state while waiting for it\n"+
			"to boot. Valid states are '%{valid}'. The machine is in the\n"+
			"'%{invalid}' state.")
	ErrBusy = apperr.New("hyperv_machine_busy",
		"The machine is in the state '%{state}', in which it cannot be started. Wait a\n"+
			"moment, or look at it in Hyper-V Manager, and try again.")
	// ErrGuestUnknown: something must be done in a guest that was not detected.
	ErrGuestUnknown = apperr.New("guest_not_detected",
		"vgo cannot %{what}: it could not detect the guest system of the machine")
	ErrGuestCapability = apperr.New("guest_capability_unsupported",
		"The guest '%{guest}' does not support %{what} yet.")
	ErrSnapshotName     = apperr.New("snapshot_name_required", "A snapshot needs a name.")
	ErrSnapshotNotFound = vagrantError("snapshot_not_found", "SnapshotNotFound",
		"The snapshot name `%{snapshot_name}` was not found for the\n"+
			"virtual machine `%{machine}`.")
	ErrNoMachine = vagrantError("vm_not_created", "VMNotCreatedError",
		"VM must be created before running this command. Run `vgo up` first.")
	ErrNotSuspended = apperr.New("vm_not_suspended",
		"The machine '%{name}' is not suspended: its state is '%{state}'. Run `vgo up`\n"+
			"to start it.")
	ErrPackage = apperr.New(apperr.CodeNotImplemented,
		"vgo cannot package a Hyper-V machine yet. Nothing was written. To make a box\n"+
			"by hand: turn the machine off, export it with Export-VM, and put the folders\n"+
			"\"Virtual Machines\" and \"Virtual Hard Disks\" of the export, with a\n"+
			"metadata.json that holds {\"provider\":\"hyperv\"}, into a gzipped tar file.")
)

// vagrantError keeps the class name Vagrant gives the error.
func vagrantError(code apperr.Code, class, message string) *apperr.Error {
	return apperr.New(code, message).WithClass("Vagrant::Errors::" + class)
}

// pluginError is vagrantError for an error of Vagrant's Hyper-V plugin.
func pluginError(code apperr.Code, class, message string) *apperr.Error {
	return apperr.New(code, message).WithClass("VagrantPlugins::HyperV::Errors::" + class)
}

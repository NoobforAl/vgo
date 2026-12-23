// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package driver

import "github.com/NoobforAl/vgo/internal/apperr"

// Errors to compare with errors.Is.
var (
	ErrNotDetected = vagrantError("virtualbox_not_detected", "VirtualBoxNotDetected",
		"vgo could not detect VirtualBox! Make sure VirtualBox is properly installed.\n"+
			"vgo uses the `VBoxManage` binary that ships with VirtualBox, and requires\n"+
			"this to be available on the PATH. If VirtualBox is installed, please find the\n"+
			"`VBoxManage` binary and add it to the PATH environmental variable.")
	ErrInvalidVersion = vagrantError("virtualbox_invalid_version", "VirtualBoxInvalidVersion",
		"vgo has detected that you have a version of VirtualBox installed (%{version})\n"+
			"that is not supported. Please install one of the supported versions listed below:\n\n"+
			"%{supported_versions}")
	ErrBrokenVersion = vagrantError("virtualbox_broken_version_040214", "VirtualBoxBrokenVersion040214",
		"VirtualBox 4.2.14 is installed. It contains a critical bug which prevents it\n"+
			"from working. VirtualBox 4.2.16+ fixes this problem. Please upgrade VirtualBox.")
	ErrKernelModule = vagrantError("virtualbox_kernel_module_not_loaded", "VirtualBoxKernelModuleNotLoaded",
		"VirtualBox is complaining that the kernel module is not loaded. Please\n"+
			"run `VBoxManage --version` or open the VirtualBox GUI to see the error\n"+
			"message which should contain instructions on how to fix this error.")
	ErrInstallIncomplete = vagrantError("virtualbox_install_incomplete", "VirtualBoxInstallIncomplete",
		"VirtualBox is complaining that the installation is incomplete. Please\n"+
			"run `VBoxManage --version` to see the error message which should contain\n"+
			"instructions on how to fix this error.")
	ErrCommand = vagrantError("vboxmanage_error", "VBoxManageError",
		"There was an error while executing `VBoxManage`, a CLI used by vgo\n"+
			"for controlling VirtualBox. The command and stderr is shown below.\n\n"+
			"Command: %{command}\n\nStderr: %{stderr}")
	ErrVMNotFound = apperr.New("virtualbox_vm_not_found",
		"VirtualBox has no machine with the ID %{uuid}.")
	ErrStartTimeout = apperr.New("virtualbox_start_timeout",
		"VirtualBox did not say within %{limit} minutes that the machine has started, so\n"+
			"vgo stopped waiting. VirtualBox may still be starting it: `vgo status` shows\n"+
			"what it does, and the VirtualBox window may show an error.\n\n"+
			"If it happens again, `--debug` shows where the time goes.")
	ErrInvalidID = apperr.New("virtualbox_invalid_id",
		"%{uuid} is not the ID of a VirtualBox machine, so vgo will not act on it.")
	ErrNoName = vagrantError("virtualbox_no_name", "VirtualBoxNoName",
		"vgo was unable to determine the recommended name for your VirtualBox VM.\n"+
			"This is usually an issue with VirtualBox. The output from VirtualBox is shown\n"+
			"below, which may contain an error to fix.\n\nVirtualBox output:\n\n%{output}")
	ErrNameExists = vagrantError("virtualbox_name_exists", "VirtualBoxNameExists",
		"The name of your virtual machine couldn't be set because VirtualBox\n"+
			"is reporting another VM with that name already exists. To fix this, verify that\n"+
			"no VMs with that name do exist (by opening the VirtualBox GUI).\n\n"+
			"VirtualBox error:\n\n%{stderr}")
	ErrMachineFolder = vagrantError("virtualbox_machine_folder_not_found", "VirtualBoxMachineFolderNotFound",
		"vgo failed to determine the machine folder on this host from the VirtualBox\n"+
			"system information. Try running the command again.")
	ErrImportFolder = apperr.New("virtualbox_import_folder",
		"VirtualBox did not say in which folder the new machine goes, so vgo cannot\n"+
			"tell it where to put the disk %{disk}.")
)

func vagrantError(code apperr.Code, class, message string) *apperr.Error {
	return apperr.New(code, message).WithClass("Vagrant::Errors::" + class)
}

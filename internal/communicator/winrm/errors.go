// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package winrm

import "github.com/NoobforAl/vgo/internal/apperr"

func newError(code apperr.Code, class, message string) *apperr.Error {
	return apperr.New(code, message).WithClass("VagrantPlugins::CommunicatorWinRM::Errors::" + class)
}

// The errors of the communicator. Compare them with errors.Is.
var (
	// ErrNotReady: the machine does not run, or did not answer before the time
	// given ran out.
	ErrNotReady = newError("winrm_not_ready", "WinRMNotReady",
		"The machine did not answer over WinRM.")
	ErrConnect = newError("winrm_connection_failed", "ConnectionRefused",
		"vgo could not reach %{address} with WinRM")
	ErrAuthentication = newError("winrm_authentication_failed", "AuthenticationFailed",
		"WinRM at %{address} refused the user name and password (config.winrm.username and\n"+
			"config.winrm.password). Check them, and that the machine allows the\n"+
			"authentication of config.winrm.transport %{transport}.")
	// ErrFault is what the WinRM service of the machine answered instead of
	// doing what was asked.
	ErrFault = newError("winrm_fault", "ExecutionError",
		"The WinRM service of the machine answered with an error: %{reason}")
	ErrDisconnected = newError("winrm_disconnected", "Disconnected",
		"The WinRM connection to the machine was lost before the command ended.")
	// ErrSilent ends a command when the machine stopped answering.
	ErrSilent = newError("winrm_timeout", "ConnectionTimeout",
		"The machine gave no answer for %{seconds} seconds (config.winrm.timeout).")
	ErrNoPort = newError("winrm_no_port", "WinRMNotReady",
		"Nothing forwards a port of this computer to port %{guest_port} of the machine\n"+
			"(config.winrm.guest_port), which vgo connects through. Forward it:\n\n"+
			"  config.vm.network \"forwarded_port\", guest: %{guest_port}, host: 55985, id: \"winrm\"")
	ErrTransfer = newError("winrm_transfer_failed", "TransferFailed",
		"Failed to copy %{from} to %{to} over WinRM: %{reason}")
	ErrPermissionDenied = newError("winrm_permission_denied", "TransferPermissionDenied",
		"The machine does not allow copying %{from} to %{to}: %{reason}")
	// ErrElevated: the scheduled task of a privileged command did not run it.
	ErrElevated = newError("winrm_elevated_failed", "ElevatedFailed",
		"The elevated command could not be run in the machine: %{reason}\n"+
			"It runs as a scheduled task with the WinRM user name and password, which\n"+
			"needs that user to be an administrator. \"privileged: false\" runs it\n"+
			"without the task.")
	ErrCommandLine = newError("winrm_bad_command", "ExecutionError",
		"A command for the cmd shell must not hold \"]]>\".")
	// ErrInvalidCommunicator: a command about WinRM, for a machine without it.
	ErrInvalidCommunicator = apperr.New("winrm_invalid_communicator",
		"The machine '%{name}' is not reached with WinRM, which this command needs.\n"+
			"It is for Windows guests with config.vm.communicator = \"winrm\".").
		WithClass("Vagrant::Errors::WinRMInvalidCommunicator")
)

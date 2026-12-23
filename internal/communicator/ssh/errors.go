// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package ssh

import "github.com/NoobforAl/vgo/internal/apperr"

func newError(code apperr.Code, class, message string) *apperr.Error {
	return apperr.New(code, message).WithClass("Vagrant::Errors::" + class)
}

// The errors of the communicator. Compare them with errors.Is.
var (
	// ErrUnsupportedSetting: a config.ssh setting vgo does not act on yet.
	ErrUnsupportedSetting = apperr.New(apperr.CodeNotImplemented,
		"config.ssh.%{setting} is not implemented yet: %{reason}")
	// ErrNotReady: the provider has no SSH details, or the machine did not
	// answer before the time given ran out.
	ErrNotReady = newError("ssh_not_ready", "SSHNotReady",
		"The machine did not answer over SSH.")
	ErrConnect = newError("ssh_connection_failed", "SSHConnectionRefused",
		"vgo could not connect to %{address} with SSH: %{reason}")
	ErrAuthentication = newError("ssh_authentication_failed", "SSHAuthenticationFailed",
		"SSH authentication failed! This is typically caused by the public/private keypair for the SSH user "+
			"not being properly set on the guest VM. Please verify that the guest VM is setup with the proper "+
			"public key, and that the private key path for vgo is setup properly as well.")
	ErrHostKey = newError("ssh_host_key_mismatch", "NetSSHException",
		"The SSH host key of %{address} is not the one seen before (config.ssh.verify_host_key is %{mode}).")
	ErrKeyFile = newError("ssh_key_unusable", "SSHKeyTypeNotSupported",
		"The private key %{path} cannot be used: %{reason}")
	// ErrDisconnected: the connection dropped before a command ended.
	ErrDisconnected = newError("ssh_disconnected", "SSHDisconnected",
		"The SSH connection to the machine was closed before the command ended.")
	ErrNoExitStatus = newError("ssh_no_exit_status", "SSHNoExitStatus",
		"The SSH command ended, but vgo did not receive an exit status. This indicates that the command was "+
			"terminated unexpectedly%{signal}.")
	ErrChannel = newError("ssh_channel_failed", "SSHChannelOpenFail",
		"The SSH server refused %{what}.")
	ErrInvalidShell = newError("ssh_invalid_shell", "SSHInvalidShell",
		"The configured shell (config.ssh.shell) is invalid and unable to properly execute commands. The most "+
			"common cause for this is using a shell that is unavailable on the system. Please verify you're using "+
			"the full path to the shell and that the shell is executable by the SSH user.")
	ErrPermissionDenied = newError("scp_permission_denied", "SCPPermissionDenied",
		"Failed to upload a file to the guest VM due to a permissions error. This is normally because the SSH "+
			"user doesn't have permission to write to the destination location.\n\nSource: %{from}\nDest: %{to}")
	ErrTransfer = newError("ssh_transfer_failed", "SCPUnavailable",
		"Failed to copy %{from} to %{to}: %{reason}")
	ErrKeyTypeUnsupportedByServer = newError("ssh_key_type_not_supported_by_server", "SSHKeyTypeNotSupportedByServer",
		"The machine does not accept keys of type %{type} (config.ssh.key_type). It accepts: %{available}")
	ErrInsertKey = newError("ssh_insert_key_failed", "SSHInsertKeyUnsupported",
		"vgo could not replace the insecure key: %{reason}")
)

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import "github.com/NoobforAl/vgo/internal/apperr"

// The errors of the provisioners. Compare them with errors.Is.
var (
	// ErrUnsupported: a provisioner or a setting vgo does not act on.
	ErrUnsupported = apperr.New(apperr.CodeUnsupported,
		"The provisioner %{provisioner}: %{what} is not supported yet. %{reason}")
	ErrInvalid = apperr.New("provisioner_invalid",
		"The provisioner %{provisioner} cannot run: %{reason}")
	// ErrPlugin: the plugin of a provisioner failed, in its own words.
	ErrPlugin = apperr.New("provisioner_plugin_failed",
		"The plugin of the provisioner %{provisioner}, of the type \"%{type}\", %{what}:\n\n%{reason}")
	ErrGuest = apperr.New(apperr.CodeUnsupported,
		"The guest '%{guest}' of the machine does not support %{what} yet.")
	ErrScript = apperr.New("shell_script_unavailable",
		"The script of the provisioner %{provisioner} could not be read: %{reason}")
	// ErrBadExit: a script ended with a status other than 0.
	ErrBadExit = apperr.New("ssh_bad_exit_status",
		"The SSH command responded with a non-zero exit status (%{status}). vgo\n"+
			"assumes that this means the command failed. The output for this command\n"+
			"should be in the log above. Please read the output to determine what\n"+
			"went wrong.").
		WithClass("Vagrant::Errors::VagrantError")
)

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package external

import "github.com/NoobforAl/vgo/internal/apperr"

// Errors to compare with errors.Is.
var (
	// ErrPlugin: a call to the plugin failed.
	ErrPlugin = apperr.New("provider_plugin_failed",
		"The plugin '%{plugin}' of the provider '%{provider}' could not %{what}:\n\n%{reason}")
	// ErrAnswer: the plugin breaks the rules of pkg/sdk.
	ErrAnswer = apperr.New("provider_plugin_answer",
		"The plugin '%{plugin}' of the provider '%{provider}' answered with something vgo\n"+
			"cannot use: %{what}. This is a fault in the plugin.")
	// ErrUnsupported: the configuration asks for something vgo cannot pass on.
	ErrUnsupported = apperr.New(apperr.CodeUnsupported,
		"The provider '%{provider}', which a plugin adds, does not support these\n"+
			"settings. Nothing was changed. Remove them and try again:\n\n%{settings}")
	ErrBootTimeout = vagrantError("vm_boot_timeout", "VMBootTimeout",
		"Timed out while waiting for the machine to boot. This means that\n"+
			"vgo was unable to communicate with the guest machine within\n"+
			"the configured (\"config.vm.boot_timeout\" value) time period.")
	ErrBootBadState = vagrantError("vm_boot_bad_state", "VMBootBadState",
		"The guest machine entered an invalid state while waiting for it\n"+
			"to boot. Valid states are 'running'. The machine is in the\n"+
			"'%{invalid}' state.")
	ErrStillThere = apperr.New("provider_plugin_not_destroyed",
		"The plugin '%{plugin}' said that it destroyed the machine, and now says that the\n"+
			"machine is '%{state}'. vgo keeps its record of the machine, so that you can run\n"+
			"`vgo destroy` again.")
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
)

// vagrantError keeps the class name Vagrant gives the error.
func vagrantError(code apperr.Code, class, message string) *apperr.Error {
	return apperr.New(code, message).WithClass("Vagrant::Errors::" + class)
}

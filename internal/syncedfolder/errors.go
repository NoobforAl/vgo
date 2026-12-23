// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package syncedfolder

import "github.com/NoobforAl/vgo/internal/apperr"

func newError(code apperr.Code, class, message string) *apperr.Error {
	return apperr.New(code, message).WithClass("Vagrant::Errors::" + class)
}

// The errors of the synced folders. Compare them with errors.Is.
var (
	// ErrUnsupported: a type or a setting vgo does not act on.
	ErrUnsupported = apperr.New(apperr.CodeNotImplemented,
		"The synced folder %{folder}: %{what} is not implemented yet. %{reason}")
	ErrInvalid = apperr.New("synced_folder_invalid",
		"The synced folder %{folder} cannot be used: %{reason}")
	ErrUnusable = newError("synced_folder_unusable", "SyncedFolderUnusable",
		"The synced folder type '%{type}' is reporting as unusable for\n"+
			"your current setup. Please verify you have all the proper\n"+
			"prerequisites for using this shared folder type and try again.")
	ErrNoDefaultType = newError("no_default_synced_folder_impl", "NoDefaultSyncedFolderImpl",
		"No synced folder implementation is available for the synced folder\n"+
			"%{folder}. vgo tried: %{types}. The \"virtualbox\" type needs the\n"+
			"VirtualBox provider with functional_vboxsf, and \"rsync\" needs the rsync\n"+
			"program on this computer.")
	// ErrPlugin: the plugin of a synced folder type failed, in its own words.
	ErrPlugin = apperr.New("synced_folder_plugin_failed",
		"The plugin of the synced folder type \"%{type}\" %{what}:\n\n%{reason}")
	ErrHostPath = newError("shared_folder_hostpath_missing", "VagrantError",
		"The host path of the shared folder is missing or is not a directory: %{path}")
	ErrCreate = newError("shared_folder_create_failed", "SharedFolderCreateFailed",
		"Failed to create the following shared folder on the host system. This is\n"+
			"usually because vgo does not have sufficient permissions to create\n"+
			"the folder.\n\n%{path}\n\n"+
			"Please create the folder manually or specify another path to share.")
	ErrGuest = apperr.New(apperr.CodeNotImplemented,
		"The guest '%{guest}' of the machine: %{what} is not implemented yet.")
	ErrRsyncNotFound = newError("rsync_not_found", "RSyncNotFound",
		"\"rsync\" could not be found on your PATH. Make sure that rsync\n"+
			"is properly installed on your system and available on the PATH.")
	ErrRsync = newError("rsync_error", "RSyncError",
		"There was an error when attempting to rsync a synced folder.\n"+
			"Please inspect the error message below for more info.\n\n"+
			"Host path: %{hostpath}\nGuest path: %{guestpath}\nCommand: %{command}\nError: %{stderr}")
	ErrRsyncPost = newError("rsync_post_command_error", "RSyncPostCommandError",
		"There was an error while attempting to run the post rsync\n"+
			"command for a synced folder. Please inspect the error message\n"+
			"below for more info.\n\n"+
			"Host path: %{hostpath}\nGuest path: %{guestpath}\nError: %{message}")
)

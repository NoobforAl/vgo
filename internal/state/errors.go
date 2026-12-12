// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package state

import "github.com/NoobforAl/vgo/internal/apperr"

// Codes of the errors this package raises.
const (
	CodeHomeNotAccessible   apperr.Code = "home_dir_not_accessible"
	CodeDataNotAccessible   apperr.Code = "local_data_dir_not_accessible"
	CodeLocked              apperr.Code = "state_locked"
	CodeMachineActionLocked apperr.Code = "machine_action_locked"
	CodeCorruptIndex        apperr.Code = "corrupt_machine_index"
	CodeAmbiguousID         apperr.Code = "machine_index_ambiguous_id"
	CodeInvalidName         apperr.Code = "state_invalid_name"
)

// Errors to compare with errors.Is.
var (
	ErrHomeNotAccessible = apperr.New(CodeHomeNotAccessible,
		"vgo cannot use the directory for its global state.\n\n"+
			"Directory: %{path}\nChosen by: %{source}\nReason: %{reason}").
		WithClass("Vagrant::Errors::HomeDirectoryNotAccessible")

	ErrDataNotAccessible = apperr.New(CodeDataNotAccessible,
		"vgo cannot use the directory for the state of this project.\n\n"+
			"Directory: %{path}\nChosen by: %{source}\nReason: %{reason}").
		WithClass("Vagrant::Errors::LocalDataDirectoryNotAccessible")

	// ErrLocked means that a lock is held elsewhere.
	ErrLocked = apperr.New(CodeLocked, "Another process or task holds the lock %{path}.")

	ErrMachineActionLocked = apperr.New(CodeMachineActionLocked,
		"An action '%{action}' was attempted on the machine '%{name}',\n"+
			"but another process is already executing an action on the machine.\n"+
			"vgo locks each machine for access by only one process at a time.\n"+
			"Please wait until the other vgo process finishes modifying this\n"+
			"machine, then try again.").
		WithClass("Vagrant::Errors::MachineActionLockedError")

	ErrCorruptIndex = apperr.New(CodeCorruptIndex,
		"The machine index cannot be read, and vgo will not overwrite it.\n\n"+
			"Path: %{path}\nReason: %{reason}").
		WithClass("Vagrant::Errors::CorruptMachineIndex")

	ErrAmbiguousID = apperr.New(CodeAmbiguousID,
		"More than one machine has an ID starting with '%{id}'. Use more characters.")

	ErrInvalidName = apperr.New(CodeInvalidName,
		"'%{name}' cannot be used as a file or directory name.")
)

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import "github.com/NoobforAl/vgo/internal/apperr"

// Errors to compare with errors.Is.
var (
	ErrMachineNotFound = apperr.New("machine_not_found",
		"The machine with the name '%{name}' was not found configured for\n"+
			"this Vagrant environment.").
		WithClass("Vagrant::Errors::MachineNotFound")

	ErrNoMatch = apperr.New("vm_no_match",
		"No virtual machines matched the regular expression given.").
		WithClass("Vagrant::Errors::VMNoMatchError")

	ErrBadPattern = apperr.New("vm_bad_pattern",
		"'%{pattern}' is not a regular expression vgo can use").
		WithClass("Vagrant::Errors::VMNoMatchError")

	ErrMultiVMTargetRequired = apperr.New("multi_vm_target_required",
		"This command requires a specific VM name to target in a multi-VM environment.").
		WithClass("Vagrant::Errors::MultiVMTargetRequired")

	ErrActiveDifferentProvider = apperr.New("active_machine_with_different_provider",
		"An active machine was found with a different provider. vgo\n"+
			"currently allows each machine to be brought up with only a single\n"+
			"provider at a time. A future version will remove this limitation.\n"+
			"Until then, please destroy the existing machine to up with a new\n"+
			"provider.\n\n"+
			"Machine name: %{name}\n"+
			"Active provider: %{active_provider}\n"+
			"Requested provider: %{requested_provider}").
		WithClass("Vagrant::Errors::ActiveMachineWithDifferentProvider")

	ErrProviderNotFound = apperr.New("provider_not_found",
		"The provider '%{provider}' could not be found, but was requested to\n"+
			"back the machine '%{machine}'. Please use a provider that exists.\n\n"+
			"vgo knows about the following providers: %{providers}").
		WithClass("Vagrant::Errors::ProviderNotFound")

	ErrProviderNotFoundSuggestion = apperr.New("provider_not_found_suggestion",
		"The provider '%{provider}' could not be found, but was requested to\n"+
			"back the machine '%{machine}'. Please use a provider that exists.\n\n"+
			"Did you mean '%{suggestion}'?\n\n"+
			"vgo knows about the following providers: %{providers}").
		WithClass("Vagrant::Errors::ProviderNotFoundSuggestion")

	ErrProviderNotUsable = apperr.New("provider_not_usable",
		"The provider '%{provider}' that was requested to back the machine\n"+
			"'%{machine}' is reporting that it isn't usable on this system. The\n"+
			"reason is shown below:\n\n%{message}").
		WithClass("Vagrant::Errors::ProviderNotUsable")

	ErrNoDefaultProvider = apperr.New("no_default_provider",
		"No usable default provider could be found for your system.\n\n"+
			"vgo relies on interactions with 3rd party systems, known as\n"+
			"\"providers\", to provide vgo with resources to run development\n"+
			"environments. Examples are VirtualBox, VMware, Hyper-V.\n\n"+
			"The easiest solution to this message is to install VirtualBox, which\n"+
			"is available for free on all major platforms.\n\n"+
			"If you believe you already have a provider available, make sure it\n"+
			"is properly installed and configured. You can see more details about\n"+
			"why a particular provider isn't working by forcing usage with\n"+
			"`vgo up --provider=PROVIDER`, which should give you a more specific\n"+
			"error message for that particular provider.").
		WithClass("Vagrant::Errors::NoDefaultProvider")

	ErrUnsupportedAction = apperr.New(apperr.CodeUnsupported,
		"The action '%{action}' is not supported by the provider '%{provider}'\n"+
			"of the machine '%{name}'.").
		WithClass("Vagrant::Errors::UnimplementedProviderAction")

	// ErrBatch is matched by the error of a parallel batch.
	ErrBatch = apperr.New("batch_multi_error",
		"An error occurred while executing multiple actions in parallel.\n"+
			"Any errors that occurred are shown below.\n\n%{message}").
		WithClass("Vagrant::Errors::BatchMultiError")
)

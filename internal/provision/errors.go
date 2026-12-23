// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import "github.com/NoobforAl/vgo/internal/apperr"

// The errors of the provisioners. Compare them with errors.Is.
var (
	// ErrUnsupported: a provisioner or a setting vgo does not act on.
	ErrUnsupported = apperr.New(apperr.CodeNotImplemented,
		"The provisioner %{provisioner}: %{what} is not implemented yet. %{reason}")
	ErrInvalid = apperr.New("provisioner_invalid",
		"The provisioner %{provisioner} cannot run: %{reason}")
	// ErrPlugin: the plugin of a provisioner failed, in its own words.
	ErrPlugin = apperr.New("provisioner_plugin_failed",
		"The plugin of the provisioner %{provisioner}, of the type \"%{type}\", %{what}:\n\n%{reason}")
	ErrGuest = apperr.New(apperr.CodeNotImplemented,
		"The guest '%{guest}' of the machine: %{what} is not implemented yet.")
	ErrScript = apperr.New("shell_script_unavailable",
		"The script of the provisioner %{provisioner} could not be read: %{reason}")
	// ErrCommand: a command that docker, podman or ansible_local runs in the
	// machine failed.
	ErrCommand = apperr.New("provisioner_command_failed",
		"The provisioner %{provisioner} could not %{what}: the command in the machine ended with status %{status}.\n"+
			"Its output is in the log above.")
	// ErrHostCommand: a program the "ansible" provisioner runs here failed.
	ErrHostCommand = apperr.New("ansible_command_failed",
		"The provisioner %{provisioner}: %{what} failed on this computer: %{reason}")
	ErrInstall = apperr.New(apperr.CodeUnsupported,
		"The provisioner %{provisioner} needs %{software}, which is missing, and vgo cannot install it in the "+
			"guest '%{guest}'. It installs on %{supported}. Install it with a shell provisioner that runs before "+
			"this one.")
	ErrInstallFailed = apperr.New("provisioner_install_failed",
		"The provisioner %{provisioner}: %{software} is still missing after it was installed. "+
			"The output above may say why.")
	ErrDaemon = apperr.New("docker_not_running",
		"The provisioner %{provisioner}: the Docker daemon in the machine does not run. vgo starts it on debian, "+
			"ubuntu, centos and fedora; elsewhere start it with a shell provisioner that runs before this one.")
	ErrAnsibleMissing = apperr.New("ansible_not_found",
		"The provisioner %{provisioner}: the program %{program} was not found %{where}. %{advice}")
	ErrAnsibleFile = apperr.New("ansible_file_not_found",
		"The provisioner %{provisioner}: %{setting} %{path} does not exist %{where}.")
	ErrAnsibleVersion = apperr.New("ansible_version_mismatch",
		"The provisioner %{provisioner}: version %{required} of Ansible is asked for, and %{current} is "+
			"installed %{where}.")
	// ErrFolders: a synced folder that a provisioner needs is not in the machine.
	ErrFolders = apperr.New("provisioner_folder_missing",
		"The provisioner %{provisioner}: the synced folder %{path} is not in the machine. The provisioner was "+
			"probably added after the machine was started; \"vgo reload\" sets up the folders.")
	ErrToolMissing = apperr.New("provisioner_program_missing",
		"The provisioner %{provisioner}: the program %{program} was not found in the machine. %{advice}")
	// ErrSalt: the salt command ends with status 0 also when it reaches nobody.
	ErrSalt = apperr.New("salt_no_answer",
		"The provisioner %{provisioner} could not %{what}: %{reason}.")
	ErrChefLicense = apperr.New("chef_license_needed",
		"The provisioner %{provisioner}: Chef is not in the machine, and Progress gives its packages only to "+
			"holders of a license ID. Set license_id, or use Cinc, the free build of the same program: "+
			"product = \"cinc\".")
	ErrChefConverge = apperr.New("chef_no_convergence",
		"The provisioner %{provisioner}: Chef did not complete; it ended with status %{status}. "+
			"The output above says why.%{hint}")
	// ErrBadExit: a script ended with a status other than 0.
	ErrBadExit = apperr.New("ssh_bad_exit_status",
		"The SSH command responded with a non-zero exit status (%{status}). vgo\n"+
			"assumes that this means the command failed. The output for this command\n"+
			"should be in the log above. Please read the output to determine what\n"+
			"went wrong.").
		WithClass("Vagrant::Errors::VagrantError")
)

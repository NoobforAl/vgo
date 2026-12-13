// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package cli

// builtins is every command vgo knows. A command without Run reports the phase
// that will add it, or why it is unsupported.
func (a *App) builtins() []Command {
	const cloud = "it belongs to the hosted HashiCorp Vagrant Cloud service, which vgo does not use."

	return []Command{
		{Name: "autocomplete", Primary: true, Phase: 12, Synopsis: "manages autocomplete installation on host"},
		{Name: "box", Primary: true, Phase: 4, Synopsis: "manages boxes: installation, removal, etc."},
		{Name: "cap", Unsupported: "vgo has no list of named capabilities to run.", Synopsis: "checks and executes capability"},
		{Name: "cloud", Primary: true, Unsupported: cloud, Synopsis: "manages everything related to Vagrant Cloud"},
		{Name: "destroy", Primary: true, Phase: 5, Synopsis: "stops and deletes all traces of the vgo machine"},
		{Name: "docker-exec", Phase: 8, Synopsis: "attach to an already-running docker container"},
		{Name: "docker-logs", Phase: 8, Synopsis: "outputs the logs from the Docker container"},
		{Name: "docker-run", Phase: 8, Synopsis: "run a one-off command in the context of a container"},
		{Name: "global-status", Primary: true, Phase: 7, Synopsis: "outputs status vgo environments for this user"},
		{Name: "halt", Primary: true, Phase: 5, Synopsis: "stops the vgo machine"},
		{Name: "help", Primary: true, Run: a.runHelp, Synopsis: "shows the help for a subcommand"},
		{Name: "init", Primary: true, Phase: 5, Synopsis: "initializes a new vgo environment by creating a Vagrantfile"},
		{Name: "list-commands", Run: a.runListCommands, Synopsis: "outputs all available vgo subcommands, even non-primary ones"},
		// Vagrant gives login no synopsis.
		{Name: "login", Primary: true, Unsupported: cloud},
		{Name: "package", Primary: true, Phase: 7, Synopsis: "packages a running vgo environment into a box"},
		{Name: "plugin", Aliases: []string{"plugins"}, Primary: true, Phase: 10, Synopsis: "manages plugins"},
		{Name: "port", Primary: true, Phase: 7, Synopsis: "displays information about guest port mappings"},
		{Name: "powershell", Primary: true, Phase: 9, Synopsis: "connects to machine via powershell remoting"},
		{Name: "provider", Phase: 5, Synopsis: "show provider for this environment"},
		{Name: "provision", Primary: true, Phase: 6, Synopsis: "provisions the vgo machine"},
		{Name: "push", Primary: true, Phase: 9, Synopsis: "deploys code in this environment to a configured destination"},
		{Name: "rdp", Primary: true, Phase: 9, Synopsis: "connects to machine via RDP"},
		{Name: "reload", Primary: true, Phase: 7, Synopsis: "restarts vgo machine, loads new Vagrantfile configuration"},
		{Name: "resume", Primary: true, Phase: 7, Synopsis: "resume a suspended vgo machine"},
		{Name: "rsync", Phase: 6, Synopsis: "syncs rsync synced folders"},
		{Name: "rsync-auto", Phase: 6, Synopsis: "syncs rsync synced folders when files change"},
		{Name: "snapshot", Primary: true, Phase: 7, Synopsis: "manages snapshots"},
		{Name: "ssh", Primary: true, Phase: 5, Synopsis: "connects to machine via SSH"},
		{Name: "ssh-config", Primary: true, Phase: 5, Synopsis: "outputs OpenSSH configuration for the machine"},
		{Name: "status", Primary: true, Phase: 5, Synopsis: "outputs status of the vgo machine"},
		{Name: "suspend", Primary: true, Phase: 7, Synopsis: "suspends the machine"},
		{Name: "up", Primary: true, Phase: 5, Synopsis: "starts and provisions the vgo environment"},
		{Name: "upload", Primary: true, Phase: 6, Synopsis: "upload to machine via communicator"},
		{Name: "validate", Primary: true, Phase: 2, Synopsis: "validates the Vagrantfile"},
		{Name: "version", Primary: true, Run: runVersion, Synopsis: "prints the vgo version"},
		{Name: "winrm", Primary: true, Phase: 9, Synopsis: "executes commands on a machine via WinRM"},
		{Name: "winrm-config", Primary: true, Phase: 9, Synopsis: "outputs WinRM configuration"},

		// Commands vgo adds. doctor and install are replaced by NewApp's caller.
		{Name: "doctor", Primary: true, Phase: 1, Synopsis: "checks that this computer is ready to run vgo"},
		{Name: "download", Primary: true, Phase: 4, Synopsis: "lists, resumes and cleans downloads"},
		{Name: "install", Primary: true, Phase: 1, Synopsis: "installs VirtualBox, Docker, Hyper-V or OpenSSH"},
		{Name: "verify", Primary: true, Phase: 3, Synopsis: "checks a project, state, box or file"},
	}
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package docker

import "github.com/NoobforAl/vgo/internal/apperr"

// The failures of the provider that a user can act on.
var (
	ErrUnavailable = apperr.New("docker_unavailable",
		"vgo cannot reach the Docker engine: %{reason}\n"+
			"Start Docker and check it with `docker version`.")

	ErrEndpoint = apperr.New("docker_endpoint",
		"vgo cannot use the Docker endpoint: %{reason}")

	ErrNotOurs = apperr.New("docker_container_not_ours",
		"The container %{id} recorded for the machine '%{name}' does not carry the\n"+
			"label vgo gave it, so vgo does not touch it. Look at it with `docker inspect`.\n"+
			"If it may go, remove it with `docker rm`; vgo then forgets it.")

	ErrOtherEngine = apperr.New("docker_other_engine",
		"The container of the machine '%{name}' was created on another Docker engine\n"+
			"than the one vgo talks to now. Check DOCKER_HOST and `docker context ls`, and\n"+
			"switch back. If that engine is gone for good, delete the directory\n"+
			"%{dir} to forget the machine.")

	ErrNoImage = apperr.New("docker_image_not_configured",
		"The docker provider needs an image for the machine '%{name}': set image or\n"+
			"build_dir in its provider block.")

	ErrPull = apperr.New("docker_pull_failed",
		"The image %{image} could not be pulled: %{reason}\n"+
			"For a private image, run `docker login` and `docker pull %{image}` first.")

	ErrBuild = apperr.New("docker_build_failed",
		"The image could not be built from %{dir}: %{reason}")

	ErrProgramMissing = apperr.New("docker_program_missing",
		"create_args and build_args are carried out by the docker program, which was\n"+
			"not found on PATH: %{reason}")

	ErrProgram = apperr.New("docker_program_failed",
		"`docker %{command}` failed with exit status %{code}:\n%{output}")

	ErrPortCollision = apperr.New("docker_port_collision",
		"The host port %{port} is already in use. Choose another one, or set\n"+
			"auto_correct: true on the forwarded port.")

	ErrNoFreePort = apperr.New("docker_no_free_port",
		"The host port %{port} is in use and no port in vm.usable_port_range is free.")

	ErrSyncedFolder = apperr.New("docker_synced_folder",
		"Synced folder '%{folder}': %{reason}")

	ErrVolume = apperr.New("docker_volume",
		"docker.volumes entry '%{volume}': %{reason}")

	ErrNetwork = apperr.New("docker_network",
		"Private network of the machine '%{name}': %{reason}")

	ErrPublicNetwork = apperr.New("docker_public_network",
		"public_network is not supported by the docker provider; use forwarded_port\n"+
			"or private_network.")

	ErrStateStopped = apperr.New("docker_state_stopped",
		"The container stopped right after it started, with exit status %{code}. Its\n"+
			"command has to keep running; set remains_running to false if it need not.\n"+
			"Last output of the container:\n%{output}")

	ErrStateNotRunning = apperr.New("docker_state_not_running",
		"The container never reached the running state; it is %{state}.")

	ErrBootTimeout = apperr.New("docker_boot_timeout",
		"Timed out while waiting for SSH in the container. Check that the image runs an\n"+
			"SSH server, or raise vm.boot_timeout.")

	ErrBootBadState = apperr.New("docker_boot_bad_state",
		"The container stopped while vgo waited for SSH in it (it is %{state}). Look at\n"+
			"`vgo docker-logs`.")

	ErrNotRunning = apperr.New("docker_container_not_running",
		"The container of the machine '%{name}' is not running. Start it with `vgo up`.")

	ErrNoSSH = apperr.New("docker_no_ssh",
		"The machine '%{name}' has no SSH: has_ssh is false. Set it to true for an\n"+
			"image with an SSH server, or use `vgo docker-exec`.")

	ErrNoSSHPort = apperr.New("docker_no_ssh_port",
		"Nothing leads to the SSH port %{port} of the container: it is not published\n"+
			"and the container has no address. Add a forwarded_port with id \"ssh\".")

	ErrNoCommand = apperr.New("docker_command_required",
		"There is no command to run: give one, or set cmd for the machine.")
)

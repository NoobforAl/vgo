// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import (
	"context"
	"crypto/sha1" // #nosec G505 -- names a file, as Vagrant does
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/guest"
)

const (
	cidDirectory = "/var/lib/vagrant/cids"
	// daemonTries bounds the wait for the Docker daemon to come up.
	daemonTries = 30
)

var engineNames = map[string]string{"docker": "Docker", "podman": "Podman"}

// container installs docker or podman, pulls and builds images, and keeps
// containers running, as Vagrant's two provisioners do.
func (s provisioning) container(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) error {
	in, cfg, engine := newInside(t, p), p.Container, p.Type
	var err error
	if engine == "docker" {
		err = s.ensureDocker(ctx, in)
	} else {
		err = ensurePodman(ctx, in)
	}
	if err != nil {
		return err
	}
	name := engineNames[engine]

	if len(cfg.Images) > 0 {
		in.ui.Info("Pulling " + name + " images...")
		for _, image := range cfg.Images {
			in.ui.Info("-- Image: " + image)
			if err := in.execute(ctx, "pull the image "+image, engine+" pull "+quote(image), true); err != nil {
				return err
			}
		}
	}
	if len(cfg.Builds) > 0 {
		in.ui.Info("Building " + name + " images...")
		for _, b := range cfg.Builds {
			in.ui.Info("-- Path: " + b.Path)
			words := append([]string{engine, "build"}, quoted(b.Args)...)
			words = append(words, quote(b.Path))
			if err := in.execute(ctx, "build the image of "+b.Path, strings.Join(words, " "), true); err != nil {
				return err
			}
		}
	}
	if len(cfg.Containers) > 0 {
		in.ui.Info("Starting " + name + " containers...")
		for _, r := range cfg.Containers {
			if err := runContainer(ctx, in, r); err != nil {
				return err
			}
		}
	}
	return nil
}

// sha1Hex is the name Vagrant gives the files of a container.
func sha1Hex(s string) string {
	sum := sha1.Sum([]byte(s)) // #nosec G401 -- names a file
	return hex.EncodeToString(sum[:])
}

// containerArgs are the words of "run", each quoted.
func containerArgs(r config.ContainerRun, cidfile string) []string {
	args := []string{"--cidfile=" + quote(cidfile)}
	if r.Daemonize.V {
		args = append(args, "-d")
	}
	if r.AutoAssignName.V {
		// "/" and ":" of an image name cannot be in a container name.
		args = append(args, "--name", quote(strings.NewReplacer("/", "-", ":", "-").Replace(r.Name)))
	}
	if policy := r.Restart.V; policy != "" {
		args = append(args, "--restart="+quote(policy))
	}
	args = append(args, quoted(r.Args.V)...)
	args = append(args, quote(r.Image.V))
	return append(args, quoted(r.Cmd.V)...)
}

// runContainer makes sure one container runs: it is made again when its
// arguments or its image changed, and started when it stopped.
func runContainer(ctx context.Context, in inside, r config.ContainerRun) error {
	engine := in.p.Type
	cidfile := cidDirectory + "/" + sha1Hex(r.Name)
	args := containerArgs(r, cidfile)
	sum := sha1Hex(strings.Join(args, " "))
	record := engine + "-run-" + sha1Hex(r.Name)
	data := in.t.Machine.Data()
	what := "the container " + r.Name

	in.ui.Info("-- Container: " + r.Name)
	if err := in.sudo(ctx, "make the directory of the container IDs", "mkdir -p "+cidDirectory); err != nil {
		return err
	}
	id, err := in.output(ctx, "read the ID of "+what, "cat -- "+quote(cidfile)+" 2>/dev/null || true", true)
	if err != nil {
		return err
	}
	has := func(ps string) (bool, error) {
		return in.test(ctx, engine+" "+ps+" --no-trunc | grep -wFq -- "+quote(id), true)
	}
	exists := false
	if id != "" {
		if exists, err = has("ps -q -a"); err != nil {
			return err
		}
	}
	create := func() error {
		if removeErr := in.sudo(ctx, "remove the ID of "+what, "rm -f -- "+quote(cidfile)); removeErr != nil {
			return removeErr
		}
		if runErr := in.execute(ctx, "run "+what, engine+" run "+strings.Join(args, " "), true); runErr != nil {
			return runErr
		}
		return data.WriteFile(record, []byte(sum)) //nolint:wrapcheck // already names the file
	}
	if !exists {
		return create()
	}

	changed := ""
	written, err := data.ReadFile(record)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		changed = "arguments"
	case err != nil:
		return err //nolint:wrapcheck // already names the machine
	case strings.TrimSpace(string(written)) != sum:
		changed = "arguments"
	default:
		same, inspectErr := in.test(ctx, fmt.Sprintf(`test "$(%[1]s inspect --format='{{.Image}}' %[2]s)" = `+
			`"$(%[1]s image inspect --format='{{.Id}}' %[3]s)"`, engine, quote(id), quote(r.Image.V)), true)
		if inspectErr != nil {
			return inspectErr
		}
		if !same {
			changed = "image"
		}
	}
	if changed != "" {
		in.ui.Info("Restarting the container, since its " + changed + " changed: " + r.Name)
		if err = in.sudo(ctx, "remove "+what, engine+" stop "+quote(id), engine+" rm "+quote(id)); err != nil {
			return err
		}
		return create()
	}
	running, err := has("ps -q")
	if err != nil || running {
		return err
	}
	return in.sudo(ctx, "start "+what, engine+" start "+quote(id))
}

const dockerInstalled = "test -f /bin/docker || test -f /usr/bin/docker || " +
	"test -f /usr/local/bin/docker || test -f /usr/sbin/docker"

const apt = "DEBIAN_FRONTEND=noninteractive apt-get "

// dockerInstall are the commands Vagrant installs Docker with, by guest.
func dockerInstall(ctx context.Context, in inside) ([]string, error) {
	switch name := in.t.Guest.Name(); guest.Family(name) {
	case guest.Debian, guest.Ubuntu:
		return []string{
			apt + "update -qq -y",
			apt + "install -qq -y curl apt-transport-https",
			apt + "purge -qq -y 'lxc-docker*' || true",
			"curl -sSL https://get.docker.com/ | sh",
		}, nil
	case guest.CentOS:
		return []string{
			"yum -q -y update",
			"yum -q -y remove 'docker-io*' || true",
			"yum install -y -q yum-utils",
			"yum-config-manager --add-repo https://download.docker.com/linux/centos/docker-ce.repo",
			"yum makecache",
			"yum install -y -q docker-ce",
			"systemctl start docker.service",
			"systemctl enable docker.service",
		}, nil
	case guest.Fedora:
		manager, err := rpmManager(ctx, in)
		return []string{
			manager + " -y install docker",
			"systemctl start docker.service",
			"systemctl enable docker.service",
		}, err
	default:
		return nil, ErrInstall.With("provisioner", label(in.p)).With("software", "Docker").With("guest", name).
			With("supported", "debian, ubuntu, centos and fedora")
	}
}

// startDocker asks the guest to start the daemon, where vgo knows how.
func startDocker(ctx context.Context, in inside) error {
	switch guest.Family(in.t.Guest.Name()) {
	case guest.Debian, guest.Ubuntu:
		return in.sudo(ctx, "start the Docker service", "service docker start")
	case guest.CentOS, guest.Fedora:
		return in.sudo(ctx, "start the Docker service",
			"systemctl start docker.service", "systemctl enable docker.service")
	}
	return nil
}

// ensureDocker installs Docker when it is missing, lets the login user use it
// and waits for its daemon.
func (s provisioning) ensureDocker(ctx context.Context, in inside) error {
	installed, err := in.test(ctx, dockerInstalled, true)
	if err != nil {
		return err
	}
	if !installed {
		lines, findErr := dockerInstall(ctx, in)
		if findErr != nil {
			return findErr
		}
		in.ui.Detail("Installing Docker onto the machine...")
		if err = in.sudo(ctx, "install Docker", lines...); err != nil {
			return err
		}
		if installed, err = in.test(ctx, dockerInstalled, true); err != nil {
			return err
		}
		if !installed {
			return ErrInstallFailed.With("provisioner", label(in.p)).With("software", "Docker")
		}
	}
	if err = joinDockerGroup(ctx, in); err != nil {
		return err
	}

	const running = "test -f /var/run/docker.pid"
	up, err := in.test(ctx, running, false)
	if err != nil || up {
		return err
	}
	if err = startDocker(ctx, in); err != nil {
		return err
	}
	for range daemonTries {
		if up, err = in.test(ctx, running, false); err != nil || up {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for Docker: %w", ctx.Err())
		case <-time.After(s.pause):
		}
	}
	return ErrDaemon.With("provisioner", label(in.p))
}

// joinDockerGroup lets the login user use Docker without sudo.
func joinDockerGroup(ctx context.Context, in inside) error {
	group, err := in.test(ctx, "getent group docker >/dev/null", false)
	if err != nil || !group {
		return err
	}
	member, err := in.test(ctx, "id -Gn | grep -qw docker", false)
	if err != nil || member {
		return err
	}
	user := quote(in.username())
	line := "usermod -a -G docker " + user
	if in.t.Guest.Name() == guest.Alpine {
		// Alpine comes without usermod.
		line = "addgroup " + user + " docker"
	}
	if err := in.sudo(ctx, "add the user to the docker group", line); err != nil {
		return err
	}
	// The next login has the group.
	if err := in.t.Communicator.Close(); err != nil {
		return fmt.Errorf("reset the connection: %w", err)
	}
	return nil
}

// ensurePodman installs Podman when it is missing.
func ensurePodman(ctx context.Context, in inside) error {
	const installed = "command -v podman >/dev/null"
	ok, err := in.test(ctx, installed, false)
	if err != nil || ok {
		return err
	}
	refuse := ErrInstall.With("provisioner", label(in.p)).With("software", "Podman").With("guest", in.t.Guest.Name()).
		With("supported", "centos, and redhat, rocky and alma of version 7 or 8")
	var lines []string
	switch guest.Family(in.t.Guest.Name()) {
	case guest.CentOS:
		lines = []string{"yum -q -y install podman"}
	case guest.RedHat, guest.Rocky, guest.Alma:
		release, readErr := in.output(ctx, "read the version of the system", `. /etc/os-release && echo "$VERSION_ID"`, false)
		if readErr != nil {
			return readErr
		}
		switch major, _, _ := strings.Cut(release, "."); major {
		case "7":
			lines = []string{
				"subscription-manager repos --enable=rhel-7-server-extras-rpms",
				"yum -q -y install podman",
			}
		case "8":
			lines = []string{"yum module enable -y container-tools", "yum module install -y container-tools"}
		default:
			return refuse
		}
	default:
		return refuse
	}
	in.ui.Detail("Installing Podman onto the machine...")
	if err = in.sudo(ctx, "install Podman", lines...); err != nil {
		return err
	}
	if ok, err = in.test(ctx, installed, false); err != nil {
		return err
	}
	if !ok {
		return ErrInstallFailed.With("provisioner", label(in.p)).With("software", "Podman")
	}
	return nil
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package docker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"

	"github.com/NoobforAl/vgo/internal/config"
)

// publish is one port to publish.
type publish struct {
	config.DockerPort
	// forwarded says that it comes from a forwarded_port network, whose host
	// port vgo checks, and autoCorrect that it may be changed.
	forwarded, autoCorrect bool
}

// bind is a path of the computer of the engine mounted in the container.
type bind struct {
	folder string // the name of the synced folder, or "" for a volume
	source string
	target string
	mode   string
	create bool // make the source directory
}

func (b bind) String() string {
	out := b.source + ":" + b.target
	if b.mode != "" {
		out += ":" + b.mode
	}
	return out
}

// spec is what a container is made of.
type spec struct {
	Name       string
	Image      string // what the configuration names; a built image replaces it
	Cmd        []string
	Env        []string
	Hostname   string
	Privileged bool
	Ports      []publish
	Expose     []config.DockerPort
	Binds      []bind
	Volumes    []string // targets of anonymous volumes
	CreateArgs []string

	// Only the containers of "docker-run" use these.
	TTY, Stdin, AutoRemove bool

	Labels map[string]string
}

// spec reads the configuration of the machine. It touches nothing.
func (p *provider) spec() (*spec, error) {
	vm := &p.m.Config().VM
	d := vm.Docker
	out := &spec{
		Name:       d.Name.V,
		Image:      d.Image.V,
		Cmd:        d.Cmd.V,
		Hostname:   vm.Hostname.V,
		Privileged: d.Privileged.V,
		CreateArgs: d.CreateArgs.V,
	}
	for _, e := range d.Env {
		out.Env = append(out.Env, e.Name+"="+e.Value)
	}
	for _, text := range d.Expose {
		ports, err := config.ParseDockerExpose(text)
		if err != nil {
			return nil, fmt.Errorf("docker.expose %q: %w", text, err)
		}
		out.Expose = append(out.Expose, ports...)
	}
	if err := p.publishedPorts(out); err != nil {
		return nil, err
	}
	if err := p.folderBinds(out); err != nil {
		return nil, err
	}
	if err := p.volumeBinds(out); err != nil {
		return nil, err
	}
	return out, nil
}

// publishedPorts takes the forwarded ports, as Vagrant does, then docker.ports.
func (p *provider) publishedPorts(out *spec) error {
	vm := &p.m.Config().VM
	for _, n := range vm.Networks {
		if n.Type != config.ForwardedPort || n.Disabled.V {
			continue
		}
		// The SSH port is only of use when the container has SSH.
		if n.ID == "ssh" && !vm.Docker.HasSSH.V {
			continue
		}
		port := config.DockerPort{HostIP: n.HostIP.V, Host: n.Host.V, Container: n.Guest.V, Protocol: n.Protocol.Or("tcp")}
		if port.Container < 1 || port.Container > 65535 || port.Host < 1 || port.Host > 65535 {
			return fmt.Errorf("forwarded_port %q needs guest and host ports within 1..65535", n.ID)
		}
		out.Ports = append(out.Ports, publish{DockerPort: port, forwarded: true, autoCorrect: n.AutoCorrect.V})
	}
	for _, text := range vm.Docker.Ports.V {
		ports, err := config.ParseDockerPorts(text)
		if err != nil {
			return fmt.Errorf("docker.ports %q: %w", text, err)
		}
		for _, port := range ports {
			out.Ports = append(out.Ports, publish{DockerPort: port})
		}
	}
	return nil
}

// folderBinds turns the synced folders into bind mounts.
func (p *provider) folderBinds(out *spec) error {
	for _, f := range p.m.Config().VM.SyncedFolders {
		if f.Disabled.V {
			continue
		}
		refuse := func(reason string) error {
			return ErrSyncedFolder.With("folder", f.Name).With("reason", reason)
		}
		if kind := f.Type.V; kind != "" && kind != "docker" {
			return refuse(fmt.Sprintf("the docker provider mounts folders as volumes and does not support type %q", kind))
		}
		if f.Owner.State == config.Set || f.Group.State == config.Set {
			return refuse("owner and group are not supported by the docker provider")
		}
		source, err := p.expand(f.HostPath.V)
		if err != nil {
			return err
		}
		target := f.GuestPath.V
		if !path.IsAbs(target) || strings.Contains(target, ":") {
			return refuse(`the path in the container must start with "/" and hold no ":"`)
		}
		options := slices.Clone(f.MountOptions.V)
		if c := f.DockerConsistency.V; c != "" {
			options = append(options, c)
		}
		out.Binds = append(out.Binds, bind{
			folder: f.Name, source: source, target: path.Clean(target),
			mode: strings.Join(options, ","), create: f.Create.V,
		})
	}
	return nil
}

var volumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)

// volumeBinds reads docker.volumes. A relative path is one of the project.
func (p *provider) volumeBinds(out *spec) error {
	for _, text := range p.m.Config().VM.Docker.Volumes.V {
		v, err := config.ParseDockerVolume(text)
		if err != nil {
			return ErrVolume.With("volume", text).With("reason", err.Error())
		}
		if v.Source == "" {
			out.Volumes = append(out.Volumes, v.Target)
			continue
		}
		source := v.Source
		// Anything that cannot be the name of a volume is a path.
		if !volumeName.MatchString(source) && !strings.HasPrefix(source, "/") {
			if source, err = p.expand(source); err != nil {
				return err
			}
		}
		out.Binds = append(out.Binds, bind{source: source, target: v.Target, mode: v.Mode})
	}
	return nil
}

// prepareBinds creates and checks the directories of the synced folders.
func prepareBinds(binds []bind) error {
	for i, b := range binds {
		if b.folder == "" {
			continue
		}
		if b.create {
			if err := os.MkdirAll(b.source, 0o755); err != nil { // #nosec G301 -- a folder of the project, like its other ones
				return ErrSyncedFolder.With("folder", b.folder).With("reason", "the directory cannot be made: "+err.Error())
			}
		}
		if _, err := os.Stat(b.source); errors.Is(err, fs.ErrNotExist) {
			return ErrSyncedFolder.With("folder", b.folder).
				With("reason", fmt.Sprintf("the host path %q does not exist", b.source))
		} else if err != nil {
			return ErrSyncedFolder.With("folder", b.folder).With("reason", err.Error())
		}
		resolved, err := filepath.EvalSymlinks(b.source)
		if err == nil {
			binds[i].source = resolved
		}
	}
	return nil
}

// remoteBinds refuses a synced folder with a Windows path when the engine runs
// on another computer. That engine reads the path as one of its own, and a
// Linux engine fails with "invalid mode", which does not say what is wrong.
func remoteBinds(remote string, binds []bind) error {
	if remote == "" {
		return nil
	}
	for _, b := range binds {
		if b.folder != "" && windowsPath(b.source) {
			return ErrSyncedFolder.With("folder", b.folder).With("reason", fmt.Sprintf(
				"the Docker engine runs on %s, which cannot use the path %q of this computer.\n"+
					"Turn the folder off with `disabled: true`, or give a path of that computer.", remote, b.source))
		}
	}
	return nil
}

// windowsPath reports whether the path starts with a drive letter or is a UNC
// path.
func windowsPath(path string) bool {
	if strings.HasPrefix(path, `\\`) {
		return true
	}
	return len(path) >= 3 && path[1] == ':' && (path[2] == '\\' || path[2] == '/') &&
		('a' <= path[0]|0x20 && path[0]|0x20 <= 'z')
}

// digest changes when a setting of the container does.
func (p *provider) digest(s *spec) string {
	vm := &p.m.Config().VM
	var networks []string
	for _, n := range vm.Networks {
		if n.Type == config.PrivateNetwork && !n.Disabled.V {
			networks = append(networks, strings.Join([]string{
				n.Name.V, n.AddressType.V, n.IP.V, n.Netmask.V, n.Subnet.V, strings.Join(n.Alias.V, ","),
			}, "|"))
		}
	}
	// The name is left out: vgo makes a new one every time it is not set.
	settings := *s
	settings.Name, settings.Labels = vm.Docker.Name.V, nil
	data, err := json.Marshal(struct {
		Spec                  spec
		Binds, Ports          []string
		BuildDir, Dockerfile  string
		BuildArgs, Networking []string
	}{
		settings, bindStrings(s.Binds), portStrings(s.Ports),
		vm.Docker.BuildDir.V, vm.Docker.Dockerfile.V, vm.Docker.BuildArgs.V, networks,
	})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

func bindStrings(binds []bind) []string {
	out := make([]string, len(binds))
	for i, b := range binds {
		out[i] = b.String()
	}
	return out
}

// portStrings writes ports as "docker run -p" takes them.
func portStrings(ports []publish) []string {
	out := make([]string, len(ports))
	for i, p := range ports {
		text := strconv.Itoa(p.Container)
		host := ""
		if p.Host > 0 {
			host = strconv.Itoa(p.Host)
		}
		switch {
		case p.HostIP != "":
			// JoinHostPort puts an IPv6 address in brackets.
			text = net.JoinHostPort(p.HostIP, host) + ":" + text
		case host != "":
			text = host + ":" + text
		}
		out[i] = text + "/" + p.Protocol
	}
	return out
}

// exposed returns every port the container opens.
func (s *spec) exposed() []config.DockerPort {
	out := slices.Clone(s.Expose)
	for _, p := range s.Ports {
		out = append(out, config.DockerPort{Container: p.Container, Protocol: p.Protocol})
	}
	return out
}

func dockerPort(p config.DockerPort) (network.Port, error) {
	port, ok := network.PortFrom(uint16(p.Container), network.IPProtocol(p.Protocol)) // #nosec G115 -- parsed as 16 bits
	if !ok {
		return network.Port{}, fmt.Errorf("port %d/%s is not valid", p.Container, p.Protocol)
	}
	return port, nil
}

// request returns the settings as the API of Docker takes them.
func (s *spec) request() (*container.Config, *container.HostConfig, error) {
	cfg := &container.Config{
		Image: s.Image, Cmd: s.Cmd, Env: s.Env, Labels: maps.Clone(s.Labels), Hostname: s.Hostname,
		Tty: s.TTY, OpenStdin: s.Stdin, StdinOnce: s.Stdin,
	}
	host := &container.HostConfig{Binds: bindStrings(s.Binds), Privileged: s.Privileged, AutoRemove: s.AutoRemove}
	for _, target := range s.Volumes {
		if cfg.Volumes == nil {
			cfg.Volumes = map[string]struct{}{}
		}
		cfg.Volumes[target] = struct{}{}
	}
	for _, p := range s.exposed() {
		port, err := dockerPort(p)
		if err != nil {
			return nil, nil, err
		}
		if cfg.ExposedPorts == nil {
			cfg.ExposedPorts = network.PortSet{}
		}
		cfg.ExposedPorts[port] = struct{}{}
	}
	for _, p := range s.Ports {
		port, err := dockerPort(p.DockerPort)
		if err != nil {
			return nil, nil, err
		}
		var binding network.PortBinding
		if p.HostIP != "" {
			if binding.HostIP, err = netip.ParseAddr(p.HostIP); err != nil {
				return nil, nil, fmt.Errorf("the host address %q is not an IP address: %w", p.HostIP, err)
			}
		}
		if p.Host > 0 {
			binding.HostPort = strconv.Itoa(p.Host)
		}
		if host.PortBindings == nil {
			host.PortBindings = network.PortMap{}
		}
		host.PortBindings[port] = append(host.PortBindings[port], binding)
	}
	return cfg, host, nil
}

// arguments returns the settings as "docker create" takes them, with the
// create_args of the user before the image.
func (s *spec) arguments() []string {
	args := []string{"create", "--name", s.Name}
	for _, k := range slices.Sorted(maps.Keys(s.Labels)) {
		args = append(args, "--label", k+"="+s.Labels[k])
	}
	for _, e := range s.Env {
		args = append(args, "-e", e)
	}
	for _, b := range s.Binds {
		args = append(args, "-v", b.String())
	}
	for _, v := range s.Volumes {
		args = append(args, "-v", v)
	}
	for _, p := range portStrings(s.Ports) {
		args = append(args, "-p", p)
	}
	for _, p := range s.Expose {
		args = append(args, "--expose", strconv.Itoa(p.Container)+"/"+p.Protocol)
	}
	if s.Privileged {
		args = append(args, "--privileged")
	}
	if s.Hostname != "" {
		args = append(args, "--hostname", s.Hostname)
	}
	if s.Stdin {
		args = append(args, "--interactive")
	}
	if s.TTY {
		args = append(args, "--tty")
	}
	if s.AutoRemove {
		args = append(args, "--rm")
	}
	args = append(args, s.CreateArgs...)
	args = append(args, s.Image)
	return append(args, s.Cmd...)
}

var (
	nameStart = regexp.MustCompile(`^[^a-zA-Z0-9]+`)
	notInName = regexp.MustCompile(`(?i)[^-a-z0-9_]`)
)

// containerName is Vagrant's generate_container_name.
func (p *provider) containerName() string {
	base := filepath.Base(p.m.ProjectDir()) + "_" + p.m.Name()
	base = notInName.ReplaceAllString(nameStart.ReplaceAllString(base, ""), "")
	if base = nameStart.ReplaceAllString(base, ""); base == "" {
		base = "vgo"
	}
	return fmt.Sprintf("%s_%d", base, p.host.now().Unix())
}

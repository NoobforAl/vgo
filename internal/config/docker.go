// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"errors"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// Docker holds the settings of the docker provider.
type Docker struct {
	Image      Value[string]
	BuildDir   Value[string]
	Dockerfile Value[string] // relative to BuildDir
	Name       Value[string] // of the container
	Cmd        Value[[]string]
	Ports      Value[[]string] // as "docker run -p" takes them
	Volumes    Value[[]string] // as "docker run -v" takes them

	// CreateArgs and BuildArgs are extra arguments for "docker create" and
	// "docker build". Using either one makes vgo run the docker program.
	CreateArgs Value[[]string]
	BuildArgs  Value[[]string]

	Privileged     Value[bool]
	HasSSH         Value[bool]
	Pull           Value[bool]
	RemainsRunning Value[bool]
	StopTimeout    Value[int] // seconds
	compose        Value[bool]
	forceHostVM    Value[bool]

	// Env is sorted by name. Layers merge it name by name.
	Env []EnvVar
	// Expose collects the ports of every layer.
	Expose []string
}

var dockerFields = fields[Docker]{
	key("image", func(v *Docker) *Value[string] { return &v.Image }, readString),
	key("build_dir", func(v *Docker) *Value[string] { return &v.BuildDir }, readString),
	key("dockerfile", func(v *Docker) *Value[string] { return &v.Dockerfile }, readString),
	key("name", func(v *Docker) *Value[string] { return &v.Name }, readString),
	key("cmd", func(v *Docker) *Value[[]string] { return &v.Cmd }, readTexts),
	key("ports", func(v *Docker) *Value[[]string] { return &v.Ports }, readTexts),
	key("volumes", func(v *Docker) *Value[[]string] { return &v.Volumes }, readTexts),
	key("create_args", func(v *Docker) *Value[[]string] { return &v.CreateArgs }, readArray),
	key("build_args", func(v *Docker) *Value[[]string] { return &v.BuildArgs }, readArray),
	key("privileged", func(v *Docker) *Value[bool] { return &v.Privileged }, readBool),
	key("has_ssh", func(v *Docker) *Value[bool] { return &v.HasSSH }, readBool),
	key("pull", func(v *Docker) *Value[bool] { return &v.Pull }, readBool),
	key("remains_running", func(v *Docker) *Value[bool] { return &v.RemainsRunning }, readBool),
	key("stop_timeout", func(v *Docker) *Value[int] { return &v.StopTimeout }, readInt),
	// Accepted only when false, which is how vgo behaves; see dockerDecoder.
	key("compose", func(v *Docker) *Value[bool] { return &v.compose }, readBool),
	key("force_host_vm", func(v *Docker) *Value[bool] { return &v.forceHostVM }, readBool),
	{name: "env", set: setDockerEnv, merge: func(dst, src *Docker) {
		for _, e := range src.Env {
			dst.putEnv(e)
		}
	}},
	{name: "expose", set: setDockerExpose, merge: func(dst, src *Docker) {
		for _, p := range src.Expose {
			if !slices.Contains(dst.Expose, p) {
				dst.Expose = append(dst.Expose, p)
			}
		}
	}},
}

func setDockerEnv(dst *Docker, v source.Value, _ source.Pos) error {
	dst.Env = nil
	if v.Kind == source.Null {
		return nil
	}
	entries, err := readMap(v)
	if err != nil {
		return err
	}
	for _, e := range entries {
		text, err := readText(e.Value)
		if err != nil {
			return errors.New("every value of env must be a string or number")
		}
		dst.putEnv(EnvVar{Name: e.Key, Value: text})
	}
	return nil
}

func (v *Docker) putEnv(e EnvVar) {
	i, found := slices.BinarySearchFunc(v.Env, e.Name, func(x EnvVar, name string) int {
		return strings.Compare(x.Name, name)
	})
	if found {
		v.Env[i] = e
		return
	}
	v.Env = slices.Insert(v.Env, i, e)
}

func setDockerExpose(dst *Docker, v source.Value, _ source.Pos) error {
	dst.Expose = nil
	if v.Kind == source.Null {
		return nil
	}
	ports, err := readTexts(v)
	if err != nil {
		return err
	}
	dst.Expose = ports
	return nil
}

const (
	noCompose  = "Docker Compose is not implemented yet; define each container as a machine with vm.define"
	noHostVM   = "a Docker host VM is not implemented yet; vgo uses the Docker of this computer (DOCKER_HOST or the current context)"
	noRegistry = "logging in to a registry is not implemented yet; run `docker login` and `docker pull` for the image before `vgo up`"
)

// dockerRefused are the settings of Vagrant that vgo does not have, and why.
var dockerRefused = map[string]string{
	"compose_configuration":     noCompose,
	"vagrant_vagrantfile":       noHostVM,
	"vagrant_machine":           noHostVM,
	"host_vm_build_dir_options": noHostVM,
	"git_repo":                  "building from a git repository is not implemented yet; clone it and set build_dir",
	"auth_server":               noRegistry,
	"email":                     noRegistry,
	"username":                  noRegistry,
	"password":                  noRegistry,
}

// docker decodes one docker provider block.
func (d *decoder) docker(nodes []source.Node) *Docker {
	v := &Docker{}
	for _, n := range nodes {
		switch n := n.(type) {
		case source.Setting:
			d.dockerSetting(v, n)
		case source.Call:
			if name := strings.Join(n.Path, "."); name == "link" {
				d.missingf(n.Pos, "docker.link is not implemented yet; put both containers on a private_network and use their names")
			} else {
				d.errorf(n.Pos, "unknown docker method %q: the docker provider has only settings", name)
			}
		default:
			d.errorf(source.Pos{}, "unsupported configuration node %T", n)
		}
	}
	return v
}

func (d *decoder) dockerSetting(v *Docker, s source.Setting) {
	name := strings.Join(s.Path, ".")
	if reason, refused := dockerRefused[name]; refused {
		if s.Value.Kind == source.Null {
			return
		}
		if name == "password" && s.Value.Kind == source.String && s.Value.Str != "" {
			d.sensitive = append(d.sensitive, s.Value.Str)
		}
		d.missingf(s.Pos, "docker.%s: %s", name, reason)
		return
	}
	if s.Value.Kind == source.Bool && s.Value.Bool {
		switch name {
		case "compose":
			d.missingf(s.Pos, "docker.compose: %s", noCompose)
			return
		case "force_host_vm":
			d.missingf(s.Pos, "docker.force_host_vm: %s", noHostVM)
			return
		}
	}
	assign(d, dockerFields, v, "docker", name, s.Value, s.Pos)
}

// compileDocker merges the blocks of all layers and applies the defaults. As in
// Vagrant, a layer that names an image drops the build directory of an earlier
// one, and the other way around.
func compileDocker(blocks []*Docker) *Docker {
	out := &Docker{}
	for _, b := range blocks {
		if b.Image.State == Set {
			out.BuildDir = Value[string]{}
		}
		if b.BuildDir.State == Set {
			out.Image = Value[string]{}
		}
		dockerFields.merge(out, b)
	}
	boolDefault(&out.Privileged, false)
	boolDefault(&out.HasSSH, false)
	boolDefault(&out.Pull, false)
	boolDefault(&out.RemainsRunning, true)
	fallback(&out.StopTimeout, 1)
	return out
}

// DockerPort is one port of a container, published or only exposed.
type DockerPort struct {
	HostIP    string // empty means every address of this computer
	Host      int    // 0 lets Docker choose
	Container int
	Protocol  string // tcp, udp or sctp
}

// ParseDockerPorts reads one entry of docker.ports, in the forms "docker run -p"
// takes: [[address:]host:]container[/protocol], where host and container may be
// ranges of the same length.
func ParseDockerPorts(spec string) ([]DockerPort, error) {
	bad := errors.New(`expected [[address:]host:]container[/protocol], such as "8080:80" or "127.0.0.1:53:53/udp"`)
	rest, protocol, err := cutProtocol(spec)
	if err != nil {
		return nil, err
	}
	var address string
	if after, ok := strings.CutPrefix(rest, "["); ok { // an IPv6 address
		if address, rest, ok = strings.Cut(after, "]:"); !ok {
			return nil, bad
		}
	} else if parts := strings.Split(rest, ":"); len(parts) == 3 {
		address, rest = parts[0], parts[1]+":"+parts[2]
	}
	if address != "" {
		if _, err = netip.ParseAddr(address); err != nil {
			return nil, errors.New("the host address is not an IP address")
		}
	}
	host, inside, published := strings.Cut(rest, ":")
	if !published {
		host, inside = "", rest
	}
	first, last, err := portRange(inside)
	if err != nil {
		return nil, bad
	}
	hostFirst, hostLast := 0, 0
	if host != "" {
		if hostFirst, hostLast, err = portRange(host); err != nil {
			return nil, bad
		}
		if hostLast-hostFirst != last-first {
			return nil, errors.New("the host and container ranges must have the same length")
		}
	}
	out := make([]DockerPort, 0, last-first+1)
	for i := range last - first + 1 {
		p := DockerPort{HostIP: address, Container: first + i, Protocol: protocol}
		if hostFirst > 0 {
			p.Host = hostFirst + i
		}
		out = append(out, p)
	}
	return out, nil
}

// ParseDockerExpose reads one entry of docker.expose: port[-port][/protocol].
func ParseDockerExpose(spec string) ([]DockerPort, error) {
	rest, protocol, err := cutProtocol(spec)
	if err != nil {
		return nil, err
	}
	first, last, err := portRange(rest)
	if err != nil {
		return nil, errors.New(`expected port[/protocol], such as 80 or "53/udp"`)
	}
	out := make([]DockerPort, 0, last-first+1)
	for port := first; port <= last; port++ {
		out = append(out, DockerPort{Container: port, Protocol: protocol})
	}
	return out, nil
}

func cutProtocol(spec string) (rest, protocol string, err error) {
	rest, protocol, found := strings.Cut(spec, "/")
	if !found {
		return rest, "tcp", nil
	}
	protocol = strings.ToLower(protocol)
	if protocol != "tcp" && protocol != "udp" && protocol != "sctp" {
		return "", "", errors.New("the protocol must be tcp, udp or sctp")
	}
	return rest, protocol, nil
}

func portRange(text string) (first, last int, err error) {
	a, b, isRange := strings.Cut(text, "-")
	if !isRange {
		b = a
	}
	x, errA := strconv.ParseUint(a, 10, 16)
	y, errB := strconv.ParseUint(b, 10, 16)
	if errA != nil || errB != nil || x == 0 || y < x {
		return 0, 0, errors.New("not a port")
	}
	return int(x), int(y), nil
}

// DockerVolume is one entry of docker.volumes.
type DockerVolume struct {
	Source string // a path, a volume name, or empty for an anonymous volume
	Target string // the path in the container
	Mode   string // such as "ro"
}

// ParseDockerVolume reads [source:]target[:mode]. A drive letter such as C:\ is
// part of the path.
func ParseDockerVolume(spec string) (DockerVolume, error) {
	var parts []string
	pieces := strings.Split(spec, ":")
	for i := 0; i < len(pieces); i++ {
		p := pieces[i]
		if len(p) == 1 && i+1 < len(pieces) && isDriveLetter(p[0]) &&
			(strings.HasPrefix(pieces[i+1], `\`) || strings.HasPrefix(pieces[i+1], "/")) {
			p += ":" + pieces[i+1]
			i++
		}
		parts = append(parts, p)
	}
	var v DockerVolume
	switch len(parts) {
	case 1:
		v.Target = parts[0]
	case 2:
		v.Source, v.Target = parts[0], parts[1]
	case 3:
		v.Source, v.Target, v.Mode = parts[0], parts[1], parts[2]
	default:
		return v, errors.New("expected [source:]target[:mode]")
	}
	if len(parts) > 1 && v.Source == "" {
		return v, errors.New("the source is empty")
	}
	if !strings.HasPrefix(v.Target, "/") {
		return v, errors.New("the path in the container must start with /")
	}
	return v, nil
}

func isDriveLetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

// containerName is what Docker accepts as the name of a container.
var containerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)

// docker checks the settings of a docker machine.
func (c *checker) docker(vm *VM) {
	if vm.Docker != nil {
		c.dockerSource(vm.Docker)
		c.dockerValues(vm.Docker)
	}
	c.dockerMachine(vm)
}

// dockerSource checks where the image of the container comes from.
func (c *checker) dockerSource(d *Docker) {
	image, hasImage := d.Image.Get()
	dir, hasDir := d.BuildDir.Get()
	switch {
	case hasImage && hasDir:
		c.errorf(d.BuildDir.Pos, "only one of docker.image and docker.build_dir can be set")
	case !hasImage && !hasDir:
		c.errorf(source.Pos{}, "the docker provider needs an image: set image or build_dir in its provider block")
	}
	// An image that starts with "-" would be read as a flag by the docker program.
	if hasImage && (image == "" || strings.HasPrefix(image, "-") || strings.ContainsFunc(image, spaceOrControl)) {
		c.errorf(d.Image.Pos, "docker.image %q is not an image reference such as \"nginx:alpine\"", image)
	}
	if !hasDir {
		if d.Dockerfile.State == Set {
			c.errorf(d.Dockerfile.Pos, "docker.dockerfile has no effect without build_dir")
		}
		if len(d.BuildArgs.V) > 0 {
			c.errorf(d.BuildArgs.Pos, "docker.build_args has no effect without build_dir")
		}
		return
	}
	if d.Pull.V {
		c.warnf(d.Pull.Pos, `docker.pull has no effect with build_dir; to refresh the base image set build_args = ["--pull"]`)
	}
	path := c.expand(dir)
	if dir == "" || !c.isDir(path) {
		c.errorf(d.BuildDir.Pos, "docker.build_dir: directory %q does not exist", path)
		return
	}
	file := d.Dockerfile.Or("Dockerfile")
	if !filepath.IsLocal(filepath.FromSlash(file)) {
		c.errorf(d.Dockerfile.Pos, "docker.dockerfile must be a path inside build_dir")
		return
	}
	if !c.isFile(filepath.Join(path, filepath.FromSlash(file))) {
		c.errorf(d.BuildDir.Pos, "docker.build_dir %q has no file %q", path, file)
	}
}

func spaceOrControl(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }

func (c *checker) dockerValues(d *Docker) {
	if name, ok := d.Name.Get(); ok && !containerName.MatchString(name) {
		c.errorf(d.Name.Pos, "docker.name %q is invalid: use at least two letters, digits, \"_\", \".\" or \"-\", starting with a letter or digit", name)
	}
	if seconds, ok := d.StopTimeout.Get(); ok && seconds < 0 {
		c.errorf(d.StopTimeout.Pos, "docker.stop_timeout must not be negative")
	}
	for _, spec := range d.Ports.V {
		if _, err := ParseDockerPorts(spec); err != nil {
			c.errorf(d.Ports.Pos, "docker.ports %q: %v", spec, err)
		}
	}
	for _, spec := range d.Expose {
		if _, err := ParseDockerExpose(spec); err != nil {
			c.errorf(source.Pos{}, "docker.expose %q: %v", spec, err)
		}
	}
	for _, spec := range d.Volumes.V {
		if _, err := ParseDockerVolume(spec); err != nil {
			c.errorf(d.Volumes.Pos, "docker.volumes %q: %v", spec, err)
		}
	}
	for _, e := range d.Env {
		if e.Name == "" || strings.ContainsAny(e.Name, "=\x00") {
			c.errorf(source.Pos{}, "docker.env: %q is not a variable name", e.Name)
		}
	}
}

// dockerMachine refuses, or warns about, the machine settings a container
// cannot have.
func (c *checker) dockerMachine(vm *VM) {
	for _, x := range vm.Disks {
		c.errorf(x.Pos, "vm.disk is not supported by the docker provider; use docker.volumes")
	}
	for _, x := range vm.CloudInits {
		c.errorf(x.Pos, "vm.cloud_init is not supported by the docker provider")
	}
	for _, p := range vm.Provisioners {
		if p.Shell != nil && p.Shell.Reboot.V {
			c.errorf(p.Pos, "provisioner reboot is not supported by the docker provider: a container cannot reboot")
		}
	}
	if kind, ok := vm.Communicator.Get(); ok && kind != "ssh" && kind != "none" {
		c.errorf(vm.Communicator.Pos, "the docker provider supports only the communicators ssh and none")
	}
	if types, ok := vm.AllowedSyncedFolderTypes.Get(); ok && len(types) > 0 && !slices.Contains(types, "docker") {
		c.errorf(vm.AllowedSyncedFolderTypes.Pos, `vm.allowed_synced_folder_types must include "docker": the docker provider has no other type`)
	}
	for _, f := range vm.SyncedFolders {
		c.dockerFolder(f)
	}
	for _, n := range vm.Networks {
		c.dockerNetwork(n)
	}
}

func (c *checker) dockerFolder(f *SyncedFolder) {
	if f.Disabled.V {
		return
	}
	if kind, ok := f.Type.Get(); ok && kind != "" && kind != "docker" {
		c.errorf(f.Pos, "synced folder %q: the docker provider mounts folders as volumes and does not support type %q; remove the type", f.Name, kind)
		return
	}
	if f.Owner.State == Set || f.Group.State == Set {
		c.errorf(f.Pos, "synced folder %q: owner and group are not supported by the docker provider", f.Name)
	}
	if guest := f.GuestPath.V; !strings.HasPrefix(guest, "/") {
		c.errorf(f.Pos, "synced folder %q: the path in the container must start with /", f.Name)
	}
}

// virtualBoxOnly are the options of private networks that describe adapters of
// a virtual machine.
func virtualBoxOnly(n *Network) []string {
	var out []string
	add := func(name string, state State) {
		if state == Set {
			out = append(out, name)
		}
	}
	add("adapter", n.Adapter.State)
	add("adapter_ip", n.AdapterIP.State)
	add("dhcp_ip", n.DHCPIP.State)
	add("dhcp_lower", n.DHCPLower.State)
	add("dhcp_upper", n.DHCPUpper.State)
	add("mac", n.MAC.State)
	add("nic_type", n.NICType.State)
	add("intnet", n.IntNet.State)
	add("hostname", boolState(n.Hostname))
	if n.AutoConfig.State == Set && !n.AutoConfig.V {
		out = append(out, "auto_config")
	}
	return out
}

// boolState treats a false flag as not written.
func boolState(v Value[bool]) State {
	if v.V {
		return Set
	}
	return Unset
}

func (c *checker) dockerNetwork(n *Network) {
	if n.Disabled.V {
		return
	}
	for _, e := range n.ProviderOptions {
		if strings.HasPrefix(e.Key, "docker") {
			c.errorf(e.Pos, "network option %q is not supported by the docker provider", e.Key)
		}
	}
	switch n.Type {
	case ForwardedPort:
		if p := n.Protocol.V; p != "tcp" && p != "udp" {
			c.errorf(n.Pos, "forwarded_port protocol must be tcp or udp")
		}
		if ip := n.HostIP.V; ip != "" {
			if _, err := netip.ParseAddr(ip); err != nil {
				c.errorf(n.Pos, "forwarded_port host_ip %q is not an IP address", ip)
			}
		}
		if n.GuestIP.V != "" {
			c.warnf(n.Pos, "forwarded_port guest_ip has no effect with the docker provider")
		}
	case PublicNetwork:
		c.errorf(n.Pos, "public_network is not supported by the docker provider; use forwarded_port or private_network")
	case PrivateNetwork:
		if n.IP6.V != "" || strings.Contains(n.IP.V, ":") || strings.Contains(n.Subnet.V, ":") {
			c.errorf(n.Pos, "IPv6 private networks are not supported by the docker provider")
			return
		}
		if names := virtualBoxOnly(n); len(names) > 0 {
			c.warnf(n.Pos, "private_network %s: no effect with the docker provider", strings.Join(names, ", "))
		}
		c.dockerPrivateNetwork(n)
	}
}

func (c *checker) dockerPrivateNetwork(n *Network) {
	ip, hasIP := n.IP.Get()
	_, hasName := n.Name.Get()
	switch kind := n.AddressType.V; {
	case kind == "dhcp":
		if hasIP {
			c.errorf(n.Pos, `private_network: leave out ip with type "dhcp"`)
		}
		return
	case kind != "" && kind != "static":
		c.errorf(n.Pos, "private_network type %q is unknown; use dhcp or static", kind)
	case !hasIP && !hasName && n.Subnet.State != Set:
		c.errorf(n.Pos, `private_network needs ip, subnet, name or type "dhcp"`)
	}
	if hasIP {
		if addr, err := netip.ParseAddr(ip); err != nil || !addr.Is4() {
			c.errorf(n.IP.Pos, "private_network ip %q is not an IPv4 address", ip)
		}
	}
	if _, err := DockerSubnet(n); err != nil {
		c.errorf(n.Pos, "private_network: %v", err)
	}
}

// DockerSubnet returns the IPv4 subnet a private network asks for: its subnet
// option, or the one of its ip and netmask (24 bits unless said otherwise). The
// result is the zero prefix when the network names neither.
func DockerSubnet(n *Network) (netip.Prefix, error) {
	var none netip.Prefix
	if text, ok := n.Subnet.Get(); ok {
		subnet, err := netip.ParsePrefix(text)
		if err != nil || !subnet.Addr().Is4() {
			return none, errors.New(`subnet must be an IPv4 range such as "172.28.0.0/24"`)
		}
		if ip, err := netip.ParseAddr(n.IP.V); err == nil && !subnet.Contains(ip) {
			return none, errors.New("ip is not inside subnet")
		}
		return subnet.Masked(), nil
	}
	ip, err := netip.ParseAddr(n.IP.V)
	if err != nil || !ip.Is4() {
		return none, nil
	}
	bits := 24
	if mask, ok := n.Netmask.Get(); ok {
		var good bool
		if bits, good = maskBits(mask); !good {
			return none, errors.New(`netmask must be such as "255.255.255.0" or 24`)
		}
	}
	return netip.PrefixFrom(ip, bits).Masked(), nil
}

// maskBits reads a netmask written as an address or as a number of bits.
func maskBits(mask string) (int, bool) {
	if bits, err := strconv.Atoi(mask); err == nil {
		return bits, bits >= 8 && bits <= 30
	}
	addr, err := netip.ParseAddr(mask)
	if err != nil || !addr.Is4() {
		return 0, false
	}
	raw := addr.As4()
	value := uint32(raw[0])<<24 | uint32(raw[1])<<16 | uint32(raw[2])<<8 | uint32(raw[3])
	bits := 0
	for value&(1<<31) != 0 {
		bits++
		value <<= 1
	}
	return bits, value == 0 && bits >= 8 && bits <= 30
}

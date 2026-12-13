// Package docker is the Docker provider: machines that are containers. It talks
// to the engine with the Go library of Docker (ADR-030) and runs the docker
// program only to pass create_args and build_args on.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package docker

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
)

// Name is the name of the provider.
const Name = "docker"

// Files in the data directory of a machine.
const (
	ownerFile      = "docker_owner"       // the value of the owner label
	engineFile     = "docker_engine"      // the engine that holds the container
	imageFile      = "docker_build_image" // the image vgo built
	privateKeyFile = "private_key"        // the key vgo gave the container
)

// The labels on what vgo creates.
const (
	labelOwner   = "vgo.owner"   // random, one per machine
	labelMachine = "vgo.machine" // the name of the machine
	labelProject = "vgo.project" // the directory of the project
	labelConfig  = "vgo.config"  // a digest of the settings of the container
	labelRun     = "vgo.run"     // a container of "docker-run"
	labelNetwork = "vgo.network" // a network
)

// Options is what the provider needs. Everything but Progress, Scrubber and API
// is required.
type Options struct {
	Platform platform.Platform
	// Runner runs the docker program, which create_args and build_args need.
	Runner process.Runner
	Home   *state.Home
	// Progress shows the steps of "up". Nil shows nothing.
	Progress ui.Progress
	Scrubber *secrets.Scrubber
	// Connect, DetectGuest, SecureAccess and InsecureKeys are the SSH side of
	// vgo, for machines with has_ssh.
	Connect      func(m core.MachineContext, info func(context.Context) (*core.SSHInfo, error)) (core.Communicator, error)
	DetectGuest  func(ctx context.Context, c core.Communicator, configured string) (core.Guest, error)
	SecureAccess func(ctx context.Context, m core.MachineContext, c core.Communicator, g core.Guest) error
	InsecureKeys func() ([]string, error)
	// Provisioning carries out the provisioners.
	Provisioning core.Provisioning
	// API returns the client of the engine. Nil connects where the docker
	// program would: DOCKER_HOST, DOCKER_CONTEXT or the current context.
	API func(ctx context.Context) (client.APIClient, error)

	// host is replaced by tests.
	host host
}

// host is what the provider takes from the computer besides Docker.
type host struct {
	wait      func(ctx context.Context, d time.Duration) error
	poll      time.Duration // between two questions about a state
	settle    time.Duration // how long a new container has to keep running
	now       func() time.Time
	portInUse func(ctx context.Context, ip string, port int) bool
}

// backend is what the machines of one provider share.
type backend struct {
	Options

	mu     sync.Mutex
	api    client.APIClient
	remote string // the computer of the engine, when it is another one
}

// Descriptor describes the provider.
func Descriptor(o Options) core.ProviderDescriptor {
	if o.Progress == nil {
		o.Progress = ui.Discard
	}
	h := &o.host
	if h.wait == nil {
		h.wait = sleep
	}
	if h.poll == 0 {
		h.poll = 500 * time.Millisecond
	}
	if h.settle == 0 {
		h.settle = time.Second
	}
	if h.now == nil {
		h.now = time.Now
	}
	if h.portInUse == nil {
		h.portInUse = portInUse
	}
	b := &backend{Options: o}
	return core.ProviderDescriptor{
		Name:        Name,
		Priority:    5,
		Parallel:    true,
		BoxOptional: true,
		Defaultable: false,
		BoxFormats:  []string{Name},
		Usable: func(ctx context.Context) error {
			api, err := b.client(ctx)
			if err != nil {
				return err
			}
			if _, err := api.Ping(ctx, client.PingOptions{}); err != nil {
				return ErrUnavailable.With("reason", err.Error()).Wrap(err)
			}
			return nil
		},
		New: func(m core.MachineContext) (core.Provider, error) {
			if o.Home == nil || o.Runner == nil || o.Provisioning == nil || o.Connect == nil ||
				o.DetectGuest == nil || o.SecureAccess == nil || o.InsecureKeys == nil {
				return nil, errors.New("docker: the provider was made without all of its options")
			}
			return &provider{backend: b, m: m}, nil
		},
	}
}

// client connects to the engine once. A failure is tried again.
func (b *backend) client(ctx context.Context) (client.APIClient, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.api != nil {
		return b.api, nil
	}
	if b.API != nil {
		api, err := b.API(ctx)
		if err != nil {
			return nil, ErrUnavailable.With("reason", err.Error()).Wrap(err)
		}
		b.api = api
		return api, nil
	}
	e, err := resolveEndpoint(b.Platform)
	if err != nil {
		return nil, err
	}
	api, err := e.client()
	if err != nil {
		return nil, err
	}
	b.api, b.remote = api, e.remoteHost()
	return api, nil
}

// provider backs one machine.
type provider struct {
	*backend
	m core.MachineContext
}

var (
	_ core.Provider          = (*provider)(nil)
	_ core.ContainerProvider = (*provider)(nil)
	_ core.PortLister        = (*provider)(nil)
)

// Action returns the chain of the named action. Suspend, resume, snapshots and
// packaging do not exist for containers.
func (p *provider) Action(name action.Name) (action.Chain, bool) {
	switch name {
	case "up":
		return p.upChain(), true
	case "halt":
		return p.haltChain(), true
	case "destroy":
		return p.destroyChain(), true
	case "reload":
		return p.reloadChain(), true
	case "provision":
		return p.provisionChain(), true
	case "run_command":
		return p.runChain(), true
	}
	return nil, false
}

// MachineIDChanged does nothing: the provider keeps nothing about an ID.
func (p *provider) MachineIDChanged() {}

// inspect asks about the container of the machine. It returns nil when there is
// none.
func (p *provider) inspect(ctx context.Context) (*container.InspectResponse, error) {
	id := p.m.ID()
	if id == "" {
		return nil, nil
	}
	api, err := p.client(ctx)
	if err != nil {
		return nil, err
	}
	res, err := api.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		// Saying "not created" would make vgo forget a container that lives on
		// another engine.
		return nil, p.checkEngine(ctx, api)
	}
	if client.IsErrConnectionFailed(err) {
		return nil, ErrUnavailable.With("reason", err.Error()).Wrap(err)
	}
	if err != nil {
		return nil, fmt.Errorf("ask Docker about the container: %w", err)
	}
	if res.Container.State == nil || res.Container.Config == nil {
		return nil, errors.New("ask Docker about the container: the answer is incomplete")
	}
	return &res.Container, nil
}

// checkEngine refuses to take a container for gone on an engine that never had
// it.
func (p *provider) checkEngine(ctx context.Context, api client.APIClient) error {
	recorded, err := p.read(engineFile)
	if err != nil || recorded == "" {
		return err
	}
	current, err := engineID(ctx, api)
	if err != nil {
		return err
	}
	if current != "" && current != recorded {
		return ErrOtherEngine.With("name", p.m.Name()).With("dir", p.m.Data().Dir())
	}
	return nil
}

func engineID(ctx context.Context, api client.APIClient) (string, error) {
	res, err := api.Info(ctx, client.InfoOptions{})
	if err != nil {
		return "", fmt.Errorf("ask Docker about the engine: %w", err)
	}
	return res.Info.ID, nil
}

// owned is inspect for work that changes the container: it refuses one that
// vgo did not create for this machine.
func (p *provider) owned(ctx context.Context) (*container.InspectResponse, error) {
	info, err := p.inspect(ctx)
	if err != nil || info == nil {
		return nil, err
	}
	token, err := p.read(ownerFile)
	if err != nil {
		return nil, err
	}
	if token == "" || info.Config.Labels[labelOwner] != token {
		return nil, ErrNotOurs.With("id", short(info.ID)).With("name", p.m.Name())
	}
	return info, nil
}

// read returns a file of the data directory, or "" when there is none.
func (p *provider) read(name string) (string, error) {
	data, err := p.m.Data().ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s of the machine: %w", name, err)
	}
	return strings.TrimSpace(string(data)), nil
}

func (p *provider) write(name, value string) error {
	if err := p.m.Data().WriteFile(name, []byte(value)); err != nil {
		return fmt.Errorf("remember %s of the machine: %w", name, err)
	}
	return nil
}

// labels returns the labels of what vgo creates for the machine, making the
// owner value on first use.
func (p *provider) labels() (map[string]string, error) {
	token, err := p.read(ownerFile)
	if err != nil {
		return nil, err
	}
	if token == "" {
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			return nil, fmt.Errorf("make the owner label: %w", err)
		}
		token = fmt.Sprintf("%x", raw)
		if err := p.write(ownerFile, token); err != nil {
			return nil, err
		}
	}
	return map[string]string{labelOwner: token, labelMachine: p.m.Name(), labelProject: p.m.ProjectDir()}, nil
}

// The states of a machine.
const (
	stateRunning    = "running"
	stateStopped    = "stopped"
	statePaused     = "paused"
	stateRestarting = "restarting"
)

func stateOf(info *container.InspectResponse) string {
	switch {
	case info == nil:
		return string(core.StateNotCreated)
	case info.State.Paused:
		return statePaused
	case info.State.Restarting:
		return stateRestarting
	case info.State.Running:
		return stateRunning
	}
	return stateStopped
}

var stateText = map[string]core.State{
	string(core.StateNotCreated): {Short: "not created", Long: "The environment has not yet been created. Run `vgo up` to\n" +
		"create the environment. If a machine is not created, only the\n" +
		"default provider will be shown. So if a provider is not listed,\n" +
		"then the machine is not created for that environment."},
	stateRunning: {Short: "running", Long: "The container is created and running. You can stop it using\n" +
		"`vgo halt`, see logs with `vgo docker-logs`, and\n" +
		"kill/destroy it with `vgo destroy`."},
	stateStopped: {Short: "stopped", Long: "The container is created but not running. You can run it again\n" +
		"with `vgo up`. If the container always goes to \"stopped\"\n" +
		"right away after being started, it is because the command being\n" +
		"run exits and doesn't keep running."},
	statePaused:     {Short: "paused", Long: "The container is paused. Run `vgo up` to unpause it."},
	stateRestarting: {Short: "restarting", Long: "Docker is restarting the container."},
}

// State asks Docker what the container is doing.
func (p *provider) State(ctx context.Context) (core.State, error) {
	info, err := p.inspect(ctx)
	if err != nil {
		return core.State{}, err
	}
	id := stateOf(info)
	out := stateText[id]
	out.ID = core.StateID(id)
	return out, nil
}

// SSHInfo returns how to reach the container, or nil while it does not run.
func (p *provider) SSHInfo(ctx context.Context) (*core.SSHInfo, error) {
	info, err := p.owned(ctx)
	if err != nil || stateOf(info) != stateRunning {
		return nil, err
	}
	if !p.m.Config().VM.Docker.HasSSH.V {
		return nil, ErrNoSSH.With("name", p.m.Name())
	}
	cfg := p.m.Config().SSH
	guest := cfg.GuestPort.Or(22)
	address, port := p.reach(info, guest)
	if address == "" && (cfg.Host.State != config.Set || cfg.Port.State != config.Set) {
		return nil, ErrNoSSHPort.With("port", guest)
	}
	out := &core.SSHInfo{
		Host:     cfg.Host.Or(address),
		Port:     cfg.Port.Or(port),
		Username: cfg.Username.Or(cfg.Default.Username.V),
	}
	if out.PrivateKeyPaths, err = p.keys(); err != nil {
		return nil, err
	}
	return out, nil
}

// reach returns where the port of the container is reached: where Docker
// publishes it, else the address of the container itself.
func (p *provider) reach(info *container.InspectResponse, guest int) (string, int) {
	if info.NetworkSettings == nil || guest < 1 || guest > 65535 {
		return "", 0
	}
	port, ok := network.PortFrom(uint16(guest), network.TCP)
	if !ok {
		return "", 0
	}
	var best *network.PortBinding
	for _, b := range info.NetworkSettings.Ports[port] {
		// The IPv4 binding comes first when there are both.
		if best == nil || (!best.HostIP.Unmap().Is4() && b.HostIP.Unmap().Is4()) {
			best = &b
		}
	}
	if best != nil {
		if number, err := strconv.Atoi(best.HostPort); err == nil && number > 0 {
			address := best.HostIP
			switch {
			case !address.IsValid() || address.IsUnspecified():
				if p.remote != "" {
					return p.remote, number
				}
				return "127.0.0.1", number
			default:
				return address.String(), number
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(info.NetworkSettings.Networks)) {
		if n := info.NetworkSettings.Networks[name]; n != nil && n.IPAddress.IsValid() {
			return n.IPAddress.String(), guest
		}
	}
	return "", 0
}

// keys returns the private keys to log in with: the configured ones, else the
// key of the machine, else the insecure ones.
func (p *provider) keys() ([]string, error) {
	if paths := p.m.Config().SSH.PrivateKeyPath.V; len(paths) > 0 {
		out := make([]string, len(paths))
		for i, path := range paths {
			var err error
			if out[i], err = p.expand(path); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	own := filepath.Join(p.m.Data().Dir(), privateKeyFile)
	switch _, err := os.Stat(own); {
	case err == nil:
		return []string{own}, nil
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("look for the key of the machine: %w", err)
	}
	keys, err := p.InsecureKeys()
	if err != nil {
		return nil, fmt.Errorf("prepare the insecure key: %w", err)
	}
	return keys, nil
}

// expand resolves a configured path as Ruby's expand_path does from the
// project directory.
func (p *provider) expand(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := p.Platform.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find the home directory: %w", err)
		}
		return filepath.Join(home, path[1:]), nil
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	// A path that starts with a slash lies on the drive of the project.
	if strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`) {
		return filepath.Join(filepath.VolumeName(p.m.ProjectDir())+string(filepath.Separator), path), nil
	}
	return filepath.Join(p.m.ProjectDir(), path), nil
}

// ForwardedPorts returns the published ports of the container.
func (p *provider) ForwardedPorts(ctx context.Context) ([]core.ForwardedPort, error) {
	info, err := p.inspect(ctx)
	if err != nil || info == nil {
		return nil, err
	}
	var ports network.PortMap
	if info.NetworkSettings != nil {
		ports = info.NetworkSettings.Ports
	}
	// A stopped container has only what was asked for.
	if stateOf(info) != stateRunning && info.HostConfig != nil {
		ports = info.HostConfig.PortBindings
	}
	seen := map[core.ForwardedPort]bool{}
	var out []core.ForwardedPort
	for port, bindings := range ports {
		for _, b := range bindings {
			host, err := strconv.Atoi(b.HostPort)
			if err != nil || host == 0 {
				continue
			}
			f := core.ForwardedPort{Guest: int(port.Num()), Host: host}
			if !seen[f] {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	slices.SortFunc(out, func(a, b core.ForwardedPort) int {
		if a.Guest != b.Guest {
			return a.Guest - b.Guest
		}
		return a.Host - b.Host
	})
	return out, nil
}

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait: %w", ctx.Err())
	}
}

// portDialTimeout is how long a port is tried before it counts as free.
const portDialTimeout = 100 * time.Millisecond

// portInUse reports whether something accepts connections on the port. An empty
// address means all of them, so each one of this computer is tried.
func portInUse(ctx context.Context, ip string, port int) bool {
	addresses := []string{ip}
	if a, err := netip.ParseAddr(ip); ip == "" || (err == nil && a.IsUnspecified()) {
		addresses = localAddresses()
	}
	dialer := net.Dialer{Timeout: portDialTimeout}
	return slices.ContainsFunc(addresses, func(address string) bool {
		c, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(address, strconv.Itoa(port)))
		if err != nil {
			return false
		}
		// It was only opened to see that something answers.
		_ = c.Close()
		return true
	})
}

func localAddresses() []string {
	out := []string{"127.0.0.1"}
	found, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range found {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			out = append(out, n.IP.String())
		}
	}
	return out
}

// randomNumber returns a number below n.
func randomNumber(n int64) int64 {
	v, err := rand.Int(rand.Reader, big.NewInt(n))
	if err != nil {
		// The system has no randomness; the time in the name still differs.
		return 0
	}
	return v.Int64()
}

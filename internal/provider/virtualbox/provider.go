// Package virtualbox is the VirtualBox provider: the actions "up", "halt",
// "destroy" and "provision", the state of a machine, how to reach it, its
// networks and its shared folders. VBoxManage itself is run by the driver
// package.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package virtualbox

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
)

// Name is the name of the provider.
const Name = "virtualbox"

const (
	// privateKeyFile holds the key of a machine in its data directory.
	privateKeyFile = "private_key"
	// creatorFile records who created the machine; core writes it.
	creatorFile = "creator_uid"
)

// Options is what the provider needs.
type Options struct {
	Platform platform.Platform
	Runner   process.Runner
	Home     *state.Home
	Boxes    *box.Store
	// Progress shows the steps of "up". Nil shows nothing.
	Progress ui.Progress
	Scrubber *secrets.Scrubber
	// Logger gets the runs of VBoxManage and what vgo waits for, at the debug
	// level. Nil logs nothing.
	Logger *slog.Logger
	// Connect, DetectGuest and SecureAccess are the SSH side of vgo.
	Connect      func(m core.MachineContext, info func(context.Context) (*core.SSHInfo, error)) (core.Communicator, error)
	DetectGuest  func(ctx context.Context, c core.Communicator, configured string) (core.Guest, error)
	SecureAccess func(ctx context.Context, m core.MachineContext, c core.Communicator, g core.Guest) error
	InsecureKeys func() ([]string, error)
	// ConnectWinRM is the WinRM side, for Windows guests. Without it they are
	// refused.
	ConnectWinRM func(m core.MachineContext, ports core.LoopbackForwarder) (core.Communicator, error)
	// Folders and Provisioning carry out the synced folders and provisioners of
	// a machine. Both are required.
	Folders      core.Folders
	Provisioning core.Provisioning

	// host is replaced by tests.
	host host
}

// host is what the provider takes from the computer besides VirtualBox.
type host struct {
	wait      func(ctx context.Context, d time.Duration) error
	poll      time.Duration // between two questions about a state
	now       func() time.Time
	random    func() int // below 100000
	portInUse func(ctx context.Context, ip string, port int) bool
	readFile  func(string) ([]byte, error)
}

// backend is what the machines of one provider share.
type backend struct {
	Options

	mu  sync.Mutex
	drv *driver.Driver
}

// Descriptor describes the provider.
func Descriptor(o Options) core.ProviderDescriptor {
	if o.Progress == nil {
		o.Progress = ui.Discard
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	h := &o.host
	if h.wait == nil {
		h.wait = driver.Sleep
	}
	if h.poll == 0 {
		h.poll = time.Second
	}
	if h.now == nil {
		h.now = time.Now
	}
	if h.random == nil {
		h.random = randomSuffix
	}
	if h.portInUse == nil {
		h.portInUse = portInUse
	}
	if h.readFile == nil {
		h.readFile = os.ReadFile
	}
	b := &backend{Options: o}
	return core.ProviderDescriptor{
		Name:        Name,
		Priority:    6,
		Defaultable: true,
		BoxFormats:  []string{Name},
		Usable: func(ctx context.Context) error {
			_, err := b.driver(ctx)
			return err
		},
		New: func(m core.MachineContext) (core.Provider, error) {
			if o.Folders == nil || o.Provisioning == nil {
				return nil, errors.New("virtualbox: the provider was made without Folders or Provisioning")
			}
			return &provider{backend: b, m: m}, nil
		},
		PackageBase: b.packageBase,
		SnapshotNames: func(id string) []string {
			return driver.SnapshotNamesFromFiles(o.Platform, id)
		},
	}
}

// driver finds VirtualBox once. A failure is asked about again.
func (b *backend) driver(ctx context.Context) (*driver.Driver, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.drv != nil {
		return b.drv, nil
	}
	o := driver.Options{Runner: b.Runner, Platform: b.Platform, Wait: b.host.wait, Logger: b.Logger}
	if b.Scrubber != nil {
		o.Scrub = b.Scrubber.Scrub
	}
	d, err := driver.Open(ctx, o)
	if err != nil {
		return nil, fmt.Errorf("look for VirtualBox: %w", err)
	}
	b.drv = d
	return d, nil
}

// provider backs one machine.
type provider struct {
	*backend
	m core.MachineContext
}

var _ core.Provider = (*provider)(nil)

// Action returns the chain of the named action.
func (p *provider) Action(name action.Name) (action.Chain, bool) {
	switch name {
	case "up":
		return p.upChain(), true
	case "halt":
		return p.haltChain(), true
	case "destroy":
		return p.destroyChain(), true
	case "provision":
		return p.provisionChain(), true
	case "reload":
		return p.reloadChain()
	case "suspend":
		return p.suspendChain()
	case "resume":
		return p.resumeChain()
	case "snapshot_save":
		return p.snapshotSaveChain()
	case "snapshot_restore":
		return p.snapshotRestoreChain()
	case "snapshot_delete":
		return p.snapshotDeleteChain()
	case "package":
		return p.packageChain()
	}
	return nil, false
}

// MachineIDChanged does nothing: the provider keeps nothing about an ID.
func (p *provider) MachineIDChanged() {}

// State asks VirtualBox what the machine is doing.
func (p *provider) State(ctx context.Context) (core.State, error) {
	info, found, err := p.info(ctx)
	if err != nil {
		return core.State{}, err
	}
	if !found {
		return machineState(string(core.StateNotCreated)), nil
	}
	return machineState(vmState(info)), nil
}

// info asks about the machine of this provider. The second result is false
// when there is none.
func (p *provider) info(ctx context.Context) (driver.Info, bool, error) {
	id := p.m.ID()
	if id == "" {
		return driver.Info{}, false, nil
	}
	if err := p.checkOwner(); err != nil {
		return driver.Info{}, false, err
	}
	d, err := p.driver(ctx)
	if err != nil {
		return driver.Info{}, false, err
	}
	info, err := d.Info(ctx, id)
	if errors.Is(err, driver.ErrVMNotFound) {
		return driver.Info{}, false, nil
	}
	if err != nil {
		return driver.Info{}, false, fmt.Errorf("ask VirtualBox about the machine: %w", err)
	}
	return info, true, nil
}

// checkOwner refuses a machine another user created: VirtualBox would not show
// it to this one, and vgo would take it for gone.
func (p *provider) checkOwner() error {
	data, err := p.m.Data().ReadFile(creatorFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read who created the machine: %w", err)
	}
	// There are no user IDs on Windows, where 0 is recorded.
	created, uid := strings.TrimSpace(string(data)), strconv.Itoa(max(os.Getuid(), 0))
	if created != "" && created != uid {
		return ErrUserMismatch.With("original_uid", created).With("uid", uid)
	}
	return nil
}

// SSHInfo returns how to reach the machine, or nil while it does not run.
func (p *provider) SSHInfo(ctx context.Context) (*core.SSHInfo, error) {
	info, found, err := p.info(ctx)
	if err != nil || !found || vmState(info) != stateRunning {
		return nil, err
	}
	cfg := p.m.Config().SSH
	out := &core.SSHInfo{
		Host:     cfg.Host.Or("127.0.0.1"),
		Port:     cfg.Port.Or(0),
		Username: cfg.Username.Or(cfg.Default.Username.V),
	}
	if out.Port == 0 {
		guest := cfg.GuestPort.Or(22)
		if out.Port = sshPort(info.Forwards, guest); out.Port == 0 {
			return nil, ErrNoSSHPort.With("guest_port", guest)
		}
	}
	if out.PrivateKeyPaths, err = p.keys(); err != nil {
		return nil, err
	}
	return out, nil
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
			if err := p.tighten(out[i]); err != nil {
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

// tighten takes a configured key away from other users, as Vagrant does: ssh,
// which rsync runs, refuses a key they can read. Windows has no mode bits.
func (p *provider) tighten(path string) error {
	if p.Platform.OS == "windows" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 == 0 {
		return nil //nolint:nilerr // whatever reads the key reports it
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("protect the private key %q: %w", path, err)
	}
	return nil
}

// expand resolves a configured path as Ruby's expand_path does from the
// project directory.
func (p *provider) expand(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := p.Platform.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find the home directory: %w", err)
		}
		return filepath.Join(home, strings.TrimPrefix(path, "~")), nil
	}
	if filepath.IsAbs(path) {
		return path, nil
	}
	return filepath.Join(p.m.ProjectDir(), path), nil
}

// sshPort picks the host port that reaches the guest port, preferring the rule
// vgo makes, as driver/version_5_0.rb does. It returns 0 when there is none.
func sshPort(rules []driver.Forward, guest int) int {
	port, best := 0, -1
	for _, r := range rules {
		if r.GuestPort != guest || r.Protocol == "udp" {
			continue
		}
		score := 0
		if strings.EqualFold(r.Name, "ssh") {
			score += 2
		}
		if r.HostIP == "127.0.0.1" {
			score++
		}
		if score >= best {
			port, best = r.HostPort, score
		}
	}
	return port
}

const (
	stateRunning      = "running"
	statePoweroff     = "poweroff"
	stateSaved        = "saved"
	stateAbortedSaved = "aborted-saved"
	statePaused       = "paused"
	stateGuru         = "gurumeditation"
	stateStarting     = "starting"
	stateRestoring    = "restoring"
	stateInaccessible = "inaccessible"
	stateUnknown      = "unknown"
)

func vmState(info driver.Info) string {
	switch {
	case info.Inaccessible:
		return stateInaccessible
	case info.State == "":
		return stateUnknown
	}
	return info.State
}

var stateText = map[string]string{
	string(core.StateNotCreated): "The environment has not yet been created. Run `vgo up` to\n" +
		"create the environment. If a machine is not created, only the\n" +
		"default provider will be shown. So if a provider is not listed,\n" +
		"then the machine is not created for that environment.",
	stateRunning:  "The VM is running. To stop this VM, you can run `vgo halt` to\nshut it down. To restart it again, simply run `vgo up`.",
	statePoweroff: "The VM is powered off. To restart the VM, simply run `vgo up`",
	stateSaved:    "To resume this VM, simply run `vgo up`.",
	statePaused: "The VM is paused. This VM may have been paused via the VirtualBox\n" +
		"GUI or the VBoxManage command line interface. Run `vgo up` to\nunpause it.",
	"aborted": "The VM is in an aborted state. This means that it was abruptly\n" +
		"stopped without properly closing the session. Run `vgo up`\n" +
		"to resume this virtual machine. If any problems persist, you may\n" +
		"have to destroy and restart the virtual machine.",
	stateAbortedSaved: "The VM stopped abruptly and has a saved state. Run `vgo up` to resume it.",
	stateGuru: "The VM is in the \"guru meditation\" state. This is a rare case which means\n" +
		"that an internal error in VirtualBox caused the VM to fail. This is always\n" +
		"the sign of a bug in VirtualBox. You can try to bring your VM back online\n" +
		"with a `vgo up`.",
	stateInaccessible: "The VM is inaccessible! This is a rare case which means that VirtualBox\n" +
		"can't find your VM configuration. This usually happens when upgrading\n" +
		"VirtualBox, moving to a new computer, etc. Please consult VirtualBox\n" +
		"for how to handle this issue.",
	"saving": "The VM is currently saving its state. In a few moments this state\n" +
		"should transition to \"saved.\" Please run `vgo status` again\nin a few seconds.",
	"stopping": "The VM is stopping.",
	"stuck": "The VM is \"stuck!\" This is a very rare state which means that\n" +
		"VirtualBox is unable to recover the current state of the VM.\n" +
		"The only known solution to this problem is to restart your\nmachine, sorry.",
}

// machineState describes a state as Vagrant's "status" does.
func machineState(id string) core.State {
	short := strings.ReplaceAll(id, "_", " ")
	long, ok := stateText[id]
	if !ok {
		long = "The VM is in the \"" + short + "\" state."
	}
	return core.State{ID: core.StateID(id), Short: short, Long: long}
}

// portDialTimeout is how long a port is tried before it counts as free.
const portDialTimeout = 100 * time.Millisecond

// portInUse reports whether something accepts connections on the port. An
// empty address means all of them, so each one of this computer is tried.
func portInUse(ctx context.Context, ip string, port int) bool {
	addresses := []string{ip}
	if ip == "" || ip == "0.0.0.0" {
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

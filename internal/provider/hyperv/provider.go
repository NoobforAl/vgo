// Package hyperv is the Hyper-V provider: it imports a box, sets the machine up
// and runs it through Windows PowerShell, with scripts that are embedded in the
// program.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package hyperv

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
)

// Name is the name of the provider and the format of its boxes.
const Name = "hyperv"

const (
	// privateKeyFile holds the key of a machine in its data directory.
	privateKeyFile = "private_key"
	// configuredFile says that the machine has been set up once, which keeps the
	// switch it has when the configuration names none.
	configuredFile = "action_configure"
	// createFile is written before the files of a new machine are.
	createFile = "action_create"
	// setNameFile says that the machine has been given its name.
	setNameFile = "action_set_name"
)

// Options is what the provider needs.
type Options struct {
	Platform platform.Platform
	Runner   process.Runner
	Home     *state.Home
	Boxes    *box.Store
	// Progress shows the steps of "up". Nil shows nothing.
	Progress ui.Progress
	// Connect, DetectGuest, SecureAccess and InsecureKeys are the SSH side of
	// vgo.
	Connect      func(m core.MachineContext, info func(context.Context) (*core.SSHInfo, error)) (core.Communicator, error)
	DetectGuest  func(ctx context.Context, c core.Communicator, configured string) (core.Guest, error)
	SecureAccess func(ctx context.Context, m core.MachineContext, c core.Communicator, g core.Guest) error
	InsecureKeys func() ([]string, error)
	// Folders and Provisioning carry out the synced folders and provisioners of
	// a machine. Both are required.
	Folders      core.Folders
	Provisioning core.Provisioning

	// host is replaced by tests.
	host host
}

// host is what the provider takes from the computer besides PowerShell.
type host struct {
	wait   func(ctx context.Context, d time.Duration) error
	poll   time.Duration // between two questions about a machine
	now    func() time.Time
	random func() int // below 100000
}

// backend is what the machines of one provider share.
type backend struct {
	Options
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
		h.poll = time.Second
	}
	if h.now == nil {
		h.now = time.Now
	}
	if h.random == nil {
		h.random = randomSuffix
	}
	b := &backend{Options: o}
	return core.ProviderDescriptor{
		Name:        Name,
		Priority:    4,
		Defaultable: true,
		BoxFormats:  []string{Name},
		Usable:      b.usable,
		New: func(m core.MachineContext) (core.Provider, error) {
			if o.Folders == nil || o.Provisioning == nil {
				return nil, errors.New("hyperv: the provider was made without Folders or Provisioning")
			}
			return &provider{backend: b, m: m}, nil
		},
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait: %w", ctx.Err())
	case <-t.C:
		return nil
	}
}

// randomSuffix makes the names of machines made at the same moment differ.
func randomSuffix() int {
	n, err := rand.Int(rand.Reader, big.NewInt(100000))
	if err != nil {
		// The system has no randomness; the time in the name still differs.
		return 0
	}
	return int(n.Int64())
}

// shell finds PowerShell.
func (b *backend) shell() (shell, error) {
	path, err := b.Runner.LookPath(powershellName)
	if err != nil {
		return shell{}, ErrNoPowerShell.Wrap(err)
	}
	return shell{runner: b.Runner, path: path}, nil
}

// call runs one script.
func (b *backend) call(ctx context.Context, name string, in, out any) error {
	s, err := b.shell()
	if err != nil {
		return err
	}
	return s.call(ctx, name, in, out)
}

// usable says why Hyper-V cannot be used here, and what to do about it.
func (b *backend) usable(ctx context.Context) error {
	if b.Platform.OS != "windows" {
		return ErrWindowsOnly
	}
	var got struct {
		Module              bool   `json:"module"`
		Service             string `json:"service"`
		Administrator       bool   `json:"administrator"`
		HyperVAdministrator bool   `json:"hypervAdministrator"`
	}
	if err := b.call(ctx, scriptCheck, nil, &got); err != nil {
		return fmt.Errorf("look for Hyper-V: %w", err)
	}
	switch {
	case !got.Module || got.Service == "":
		return ErrNotEnabled
	case got.Service != "Running":
		return ErrServiceStopped.With("status", got.Service)
	case !got.Administrator && !got.HyperVAdministrator:
		return ErrNotAllowed
	}
	return nil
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
		return p.reloadChain(), true
	case "suspend":
		return p.suspendChain(), true
	case "resume":
		return p.resumeChain(), true
	case "snapshot_save":
		return p.snapshotSaveChain(), true
	case "snapshot_restore":
		return p.snapshotRestoreChain(), true
	case "snapshot_delete":
		return p.snapshotDeleteChain(), true
	case "package":
		return p.packageChain(), true
	}
	return nil, false
}

// MachineIDChanged does nothing: the provider keeps nothing about an ID.
func (p *provider) MachineIDChanged() {}

// The states of a machine: those of Hyper-V in lower case.
const (
	stateOff      = "off"
	stateRunning  = "running"
	stateSaved    = "saved"
	statePaused   = "paused"
	stateStarting = "starting"
)

// status is what the status script answers.
type status struct {
	State     string   `json:"state"`
	Addresses []string `json:"addresses"`
}

var machineID = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// statusInput asks about one machine.
type statusInput struct {
	VM        string `json:"vm"`
	Addresses bool   `json:"addresses"`
}

// status asks Hyper-V about the machine. The state of the answer is in lower
// case, and "not_created" when there is none.
func (p *provider) status(ctx context.Context, addresses bool) (status, error) {
	id := p.m.ID()
	if id == "" {
		return status{State: string(core.StateNotCreated)}, nil
	}
	return p.statusOf(ctx, id, addresses)
}

func (p *provider) statusOf(ctx context.Context, id string, addresses bool) (status, error) {
	if !machineID.MatchString(id) {
		return status{}, fmt.Errorf("the recorded ID %q of the machine is not one of Hyper-V", id)
	}
	var got status
	if err := p.call(ctx, scriptStatus, statusInput{VM: id, Addresses: addresses}, &got); err != nil {
		return status{}, fmt.Errorf("ask Hyper-V about the machine: %w", err)
	}
	switch got.State = strings.ToLower(got.State); got.State {
	case "":
		return status{}, errors.New("hyper-v gave no state for the machine")
	case "fastsaved":
		got.State = stateSaved
	}
	return got, nil
}

var stateText = map[string]string{
	string(core.StateNotCreated): "The environment has not yet been created. Run `vgo up` to\n" +
		"create the environment.",
	stateRunning: "The VM is running. To stop this VM, you can run `vgo halt` to\nshut it down.",
	stateOff:     "The VM is powered off. To restart the VM, simply run `vgo up`",
	stateSaved:   "The VM is suspended. To resume it, run `vgo resume` or `vgo up`.",
	statePaused:  "The VM is paused. Run `vgo up` or `vgo resume` to go on.",
}

// State asks Hyper-V what the machine is doing.
func (p *provider) State(ctx context.Context) (core.State, error) {
	got, err := p.status(ctx, false)
	if err != nil {
		return core.State{}, err
	}
	short := strings.ReplaceAll(got.State, "_", " ")
	long, ok := stateText[got.State]
	if !ok {
		long = "The VM is in the \"" + short + "\" state."
	}
	return core.State{ID: core.StateID(got.State), Short: short, Long: long}, nil
}

// pickAddress chooses where to reach the machine among what Hyper-V reports: an
// IPv4 address before an IPv6 one. The addresses come from the system inside the
// machine, so only a plain address of another computer is taken.
func pickAddress(addresses []string) string {
	var second string
	for _, text := range addresses {
		a, err := netip.ParseAddr(strings.TrimSpace(text))
		if err != nil || a.Zone() != "" {
			continue
		}
		a = a.Unmap()
		if !a.IsGlobalUnicast() && !a.IsPrivate() || a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() {
			continue
		}
		if a.Is4() {
			return a.String()
		}
		if second == "" {
			second = a.String()
		}
	}
	return second
}

// SSHInfo returns how to reach the machine, or nil while that is not known.
func (p *provider) SSHInfo(ctx context.Context) (*core.SSHInfo, error) {
	cfg := p.m.Config().SSH
	configured := cfg.Host.Or("")
	got, err := p.status(ctx, configured == "")
	if err != nil || got.State != stateRunning {
		return nil, err
	}
	out := &core.SSHInfo{
		Host:     configured,
		Port:     cfg.Port.Or(0),
		Username: cfg.Username.Or(cfg.Default.Username.V),
	}
	if out.Host == "" {
		if out.Host = pickAddress(got.Addresses); out.Host == "" {
			return nil, nil
		}
	}
	if out.Port == 0 {
		out.Port = cfg.GuestPort.Or(22)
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

// expand resolves a configured path as Ruby's expand_path does from the project
// directory.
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

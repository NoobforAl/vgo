// Package libvirt is the libvirt provider for Linux: it runs the qcow2 boxes of
// the community plugin vagrant-libvirt as QEMU machines, through virsh.
//
// Vagrant has no libvirt provider, so there was no code to port (ADR-050). How
// the steps of an action follow each other is that of the other providers.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package libvirt

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
)

// Name is the name of the provider and the format of its boxes.
const Name = "libvirt"

const (
	// privateKeyFile holds the key of a machine in its data directory.
	privateKeyFile = "private_key"
	// recordFile holds the record of a machine.
	recordFile = "libvirt.json"
	// askTimeout bounds the question whether libvirt can be used at all.
	askTimeout = 20 * time.Second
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

// host is what the provider takes from the computer besides libvirt.
type host struct {
	wait func(ctx context.Context, d time.Duration) error
	poll time.Duration // between two questions about a machine
	now  func() time.Time
	uuid func() string
	// subnets are the networks this computer is in.
	subnets func() ([]netip.Prefix, error)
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
	if h.uuid == nil {
		h.uuid = newUUID
	}
	if h.subnets == nil {
		h.subnets = hostSubnets
	}
	b := &backend{Options: o}
	return core.ProviderDescriptor{
		Name:        Name,
		Priority:    3,
		Defaultable: true,
		BoxFormats:  []string{Name},
		Usable:      b.usable,
		New: func(m core.MachineContext) (core.Provider, error) {
			if o.Folders == nil || o.Provisioning == nil {
				return nil, errors.New("libvirt: the provider was made without Folders or Provisioning")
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

// newUUID returns a random UUID. crypto/rand never fails.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func hostSubnets() ([]netip.Prefix, error) {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return nil, fmt.Errorf("list the networks of this computer: %w", err)
	}
	var out []netip.Prefix
	for _, a := range addresses {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Masked())
		}
	}
	return out, nil
}

// usable says why libvirt cannot be used here, and what to do about it.
func (b *backend) usable(ctx context.Context) error {
	if b.Platform.OS != "linux" {
		return ErrLinuxOnly
	}
	if b.Platform.Arch != "amd64" {
		return ErrArch.With("arch", b.Platform.Arch)
	}
	uri := b.Platform.Getenv(config.LibvirtURIVariable)
	if uri == "" {
		uri = config.DefaultLibvirtURI
	}
	if !config.ValidLibvirtURI(uri) {
		return ErrURI.With("uri", uri)
	}
	v, err := b.virsh(uri)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	return v.reachable(ctx)
}

// reachable reports why libvirt does not answer.
func (v virsh) reachable(ctx context.Context) error {
	res, err := v.try(ctx, nil, "uri")
	if err != nil {
		return err
	}
	if res.ExitCode == 0 {
		return nil
	}
	message := said(res)
	lower := strings.ToLower(message)
	for _, denied := range []string{"permission denied", "authentication", "access denied", "polkit"} {
		if strings.Contains(lower, denied) {
			return ErrNotAllowed.With("uri", v.uri).With("message", message)
		}
	}
	return ErrNoConnection.With("uri", v.uri).With("message", message)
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

// record is what vgo remembers about a machine, so that a change of the
// configuration does not lose it. It is written before anything is made, so that
// what an interrupted "up" left can be found.
type record struct {
	URI  string `json:"uri"`
	Pool string `json:"pool"`
	Name string `json:"name"`
	UUID string `json:"uuid"`
	// Boxes are the shared volumes the disks of the machine are based on.
	Boxes []string `json:"boxes"`
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// record reads the record of the machine. Without one it returns false.
func (p *provider) record() (record, bool, error) {
	data, err := p.m.Data().ReadFile(recordFile)
	if errors.Is(err, fs.ErrNotExist) {
		return record{}, false, nil
	}
	if err != nil {
		return record{}, false, err //nolint:wrapcheck // already names the machine
	}
	var rec record
	if err := json.Unmarshal(data, &rec); err != nil {
		return record{}, false, fmt.Errorf("read the libvirt record of machine %q: %w", p.m.Name(), err)
	}
	if !uuidPattern.MatchString(rec.UUID) || !config.ValidLibvirtURI(rec.URI) || rec.Pool == "" {
		return record{}, false, fmt.Errorf("the libvirt record of machine %q in %s is damaged", p.m.Name(), p.m.Data().Dir())
	}
	return rec, true, nil
}

func (p *provider) writeRecord(rec record) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("write the libvirt record: %w", err)
	}
	return p.m.Data().WriteFile(recordFile, data) //nolint:wrapcheck // already names the file
}

// existing returns the record of the machine that has an ID.
func (p *provider) existing() (record, error) {
	rec, ok, err := p.record()
	if err != nil {
		return rec, err
	}
	if id := p.m.ID(); !ok || rec.UUID != id {
		return rec, fmt.Errorf("the libvirt record of machine %q (ID %q) is missing from %s", p.m.Name(), id, p.m.Data().Dir())
	}
	return rec, nil
}

// The states of a machine.
const (
	stateShutoff = "shutoff"
	stateRunning = "running"
	stateSaved   = "saved"
	statePaused  = "paused"
)

// domainStates are the words of virsh.
var domainStates = map[string]string{
	"running": stateRunning, "idle": stateRunning, "paused": statePaused, "shut off": stateShutoff,
	"in shutdown": "shutting_down", "crashed": "crashed", "pmsuspended": "pmsuspended",
}

// status asks libvirt what the machine is doing.
func (p *provider) status(ctx context.Context) (string, error) {
	if p.m.ID() == "" {
		return string(core.StateNotCreated), nil
	}
	rec, err := p.existing()
	if err != nil {
		return "", err
	}
	v, err := p.virsh(rec.URI)
	if err != nil {
		return "", err
	}
	return v.state(ctx, rec.UUID)
}

func (v virsh) state(ctx context.Context, uuid string) (string, error) {
	there, err := v.has(ctx, uuid)
	if err != nil {
		return "", err
	}
	if !there {
		return string(core.StateNotCreated), nil
	}
	lines, err := v.lines(ctx, "dominfo", arg("domain", uuid))
	if err != nil {
		return "", fmt.Errorf("ask libvirt about the machine: %w", err)
	}
	info := map[string]string{}
	for _, line := range lines {
		if key, value, ok := strings.Cut(line, ":"); ok {
			info[key] = strings.TrimSpace(value)
		}
	}
	state, ok := domainStates[info["State"]]
	if !ok {
		return "", fmt.Errorf("libvirt gave the unknown state %q for the machine", info["State"])
	}
	if state == stateShutoff && info["Managed save"] == "yes" {
		return stateSaved, nil
	}
	return state, nil
}

var stateText = map[string]string{
	string(core.StateNotCreated): "The environment has not yet been created. Run `vgo up` to\n" +
		"create the environment.",
	stateRunning: "The VM is running. To stop this VM, you can run `vgo halt` to\nshut it down.",
	stateShutoff: "The VM is powered off. To restart the VM, simply run `vgo up`",
	stateSaved:   "The VM is suspended. To resume it, run `vgo resume` or `vgo up`.",
	statePaused:  "The VM is paused. Run `vgo up` or `vgo resume` to go on.",
}

// State asks libvirt what the machine is doing.
func (p *provider) State(ctx context.Context) (core.State, error) {
	got, err := p.status(ctx)
	if err != nil {
		return core.State{}, err
	}
	short := strings.ReplaceAll(got, "_", " ")
	long, ok := stateText[got]
	if !ok {
		long = "The VM is in the \"" + short + "\" state."
	}
	return core.State{ID: core.StateID(got), Short: short, Long: long}, nil
}

// SSHInfo returns how to reach the machine, or nil while that is not known.
func (p *provider) SSHInfo(ctx context.Context) (*core.SSHInfo, error) {
	cfg := p.m.Config().SSH
	got, err := p.status(ctx)
	if err != nil || got != stateRunning {
		return nil, err
	}
	out := &core.SSHInfo{
		Host:     cfg.Host.Or(""),
		Port:     cfg.Port.Or(0),
		Username: cfg.Username.Or(cfg.Default.Username.V),
	}
	if out.Host == "" {
		if out.Host, err = p.address(ctx); err != nil || out.Host == "" {
			return nil, err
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

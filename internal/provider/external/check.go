// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package external

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/syncedfolder"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// place says where a setting was written, if it was written.
func place(pos source.Pos) string {
	if pos.File == "" {
		return ""
	}
	return fmt.Sprintf(" (%s:%d)", pos.File, pos.Line)
}

// checkConfiguration refuses what cannot be carried out. boots says that the
// machine is going to be made or started, and not only to go on.
func (p *provider) checkConfiguration(ctx context.Context, s *session, req core.ProvisionRequest, boots bool) error {
	if err := p.checkSupported(s.m.Config()); err != nil {
		return err
	}
	if err := p.Provisioning.Check(ctx, s.m, req); err != nil {
		return err
	}
	if !boots {
		return nil
	}
	if err := p.checkFolders(s.m); err != nil {
		return err
	}
	return p.call(ctx, question, "accept the settings of the machine", nil,
		func(ctx context.Context, x Plugin, m *machine) error { return x.Check(ctx, m) })
}

// checkSupported refuses what neither vgo nor the plugin would act on.
func (p *provider) checkSupported(cfg *config.Config) error {
	var out []string
	add := func(pos source.Pos, format string, args ...any) {
		out = append(out, "- "+fmt.Sprintf(format, args...)+place(pos))
	}
	vm := &cfg.VM
	if _, ok := vm.BaseAddress.Get(); ok {
		add(vm.BaseAddress.Pos, "config.vm.base_address")
	}
	if c, ok := vm.Communicator.Get(); ok && c != "ssh" {
		add(vm.Communicator.Pos, "config.vm.communicator %q: only \"ssh\" works", c)
	}
	if len(vm.BoxDownloadOptions.V) > 0 {
		add(vm.BoxDownloadOptions.Pos, "config.vm.box_download_options")
	}
	for _, d := range vm.Disks {
		add(d.Pos, "config.vm.disk")
	}
	for _, c := range vm.CloudInits {
		add(c.Pos, "config.vm.cloud_init")
	}
	for _, n := range vm.Networks {
		switch {
		case n.Disabled.V || n.Type == config.ForwardedPort && n.Pos.File == "":
			// The forwarded port vgo adds by itself is written in no file.
		case n.Type != config.ForwardedPort:
			add(n.Pos, "config.vm.network %q", n.Type)
		case !p.kind.Ports:
			add(n.Pos, "config.vm.network %q: the plugin forwards no ports", n.Type)
		default:
			for _, name := range p.portOptions(n) {
				add(n.Pos, "config.vm.network %q: the option %s", n.Type, name)
			}
		}
	}
	if len(out) > 0 {
		return ErrUnsupported.With("provider", p.kind.Type).With("settings", strings.Join(out, "\n"))
	}
	return nil
}

// portOptions returns the options of a forwarded port that a plugin is not told.
func (p *provider) portOptions(n *config.Network) []string {
	var out []string
	for _, o := range []struct {
		name string
		pos  source.Pos
	}{{"guest_ip", n.GuestIP.Pos}, {"adapter", n.Adapter.Pos}, {"hostname", n.Hostname.Pos}} {
		if o.pos.File != "" {
			out = append(out, o.name)
		}
	}
	for _, e := range n.ProviderOptions {
		if strings.HasPrefix(e.Key, p.kind.Type+"__") {
			out = append(out, e.Key)
		}
	}
	return out
}

// warnIgnored says which settings have no effect with this provider. A box may
// have written them for another one, so they are no error.
func (p *provider) warnIgnored(m core.MachineContext) {
	vm := &m.Config().VM
	ignored := func(name string, pos source.Pos, why string) {
		m.UI().Warn(fmt.Sprintf("%s%s is not used by the provider '%s': %s.", name, place(pos), p.kind.Type, why))
	}
	if !p.takesBoxes() && vm.Box.V != "" {
		ignored("config.vm.box", vm.Box.Pos, "its machines need no box")
	}
	if mac, ok := vm.BaseMAC.Get(); ok && mac != "" {
		ignored("config.vm.base_mac", vm.BaseMAC.Pos, "the plugin sets up the network")
	}
	if vm.GracefulHaltTimeout.Pos.File != "" {
		ignored("config.vm.graceful_halt_timeout", vm.GracefulHaltTimeout.Pos, "the plugin turns the machine off")
	}
}

func (p *provider) takesBoxes() bool { return len(p.kind.BoxFormats) > 0 }

func (p *provider) folderHint() string {
	return "The provider '" + p.kind.Type + "' has no shared folders of its own.\n" +
		"Use type: \"rsync\" (rsync must be installed on this computer), or turn the\n" +
		"folder off, for the one of the project with:\n\n" +
		"  config.vm.synced_folder \".\", \"/vagrant\", disabled: true"
}

// view is a machine with another configuration.
type view struct {
	core.MachineContext
	cfg *config.Config
}

// Config implements core.MachineContext.
func (v view) Config() *config.Config { return v.cfg }

// isDefaultFolder reports the /vagrant folder that vgo adds by itself, which no
// file declares.
func isDefaultFolder(f *config.SyncedFolder) bool { return f.Pos.File == "" && f.Name == "/vagrant" }

// folderView is the machine as the synced folders are to see it: without the
// default folder when nothing can set that one up, which is no error (ADR-032).
func (p *provider) folderView(m core.MachineContext) core.MachineContext {
	cfg := m.Config()
	i := slices.IndexFunc(cfg.VM.SyncedFolders, isDefaultFolder)
	if i < 0 || cfg.VM.SyncedFolders[i].Disabled.V {
		return m
	}
	only := *cfg
	only.VM.SyncedFolders = cfg.VM.SyncedFolders[i : i+1]
	if !errors.Is(p.Folders.Check(view{m, &only}), syncedfolder.ErrNoDefaultType) {
		return m
	}
	without := *cfg
	without.VM.SyncedFolders = slices.Delete(slices.Clone(cfg.VM.SyncedFolders), i, i+1)
	return view{m, &without}
}

// checkFolders refuses the synced folders that cannot be set up.
func (p *provider) checkFolders(m core.MachineContext) error {
	err := p.Folders.Check(p.folderView(m))
	if errors.Is(err, syncedfolder.ErrNoDefaultType) || errors.Is(err, syncedfolder.ErrUnusable) ||
		errors.Is(err, syncedfolder.ErrUnsupported) || errors.Is(err, syncedfolder.ErrRsyncNotFound) {
		return fmt.Errorf("%w\n\n%s", err, p.folderHint())
	}
	return err //nolint:wrapcheck // already a message for the user
}

// do has the plugin do something with the machine. The first interrupt ends it.
func (p *provider) do(ctx context.Context, what string, work func(ctx context.Context, x Plugin, m *machine) error) error {
	if interrupted(ctx) {
		return action.ErrInterrupted
	}
	wait, cancel := interruptible(ctx)
	defer cancel()
	return orInterrupted(ctx, p.call(wait, labour, what, nil, work))
}

// mustBe asks what the machine is doing after the plugin said that it is done.
func (p *provider) mustBe(ctx context.Context, what string, states ...sdk.MachineState) error {
	got, err := p.state(ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(states, got) {
		return p.badAnswer(fmt.Sprintf("the machine is '%s' after it was %s", got, what))
	}
	return nil
}

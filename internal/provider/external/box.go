// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package external

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/download"
	"github.com/NoobforAl/vgo/internal/version"
)

// downloadDir of the home is where boxes are downloaded to, as "vgo box add"
// does.
const downloadDir = "tmp"

// boxSteps get the box a machine is made from, if the provider takes boxes.
func (p *provider) boxSteps() action.Chain {
	if !p.takesBoxes() {
		return nil
	}
	return action.Chain{p.handleBox()}
}

func (p *provider) findBox(cfg *config.Config) (box.Box, bool, error) {
	found, ok, err := p.Boxes.Find(box.Query{
		Name:         cfg.VM.Box.V,
		Providers:    p.kind.BoxFormats,
		Version:      cfg.VM.BoxVersion.V,
		Architecture: cfg.VM.BoxArchitecture.Or(box.ArchAuto),
	})
	if err != nil {
		return box.Box{}, false, fmt.Errorf("find the box: %w", err)
	}
	return found, ok, nil
}

// handleBox is Vagrant's HandleBox: a box that is not installed is added, and
// the configuration is read again with the Vagrantfile inside it.
func (p *provider) handleBox() action.Step {
	return step("handle_box", func(ctx context.Context, r *action.Run, s *session) error {
		s.phase("Checking the box")
		cfg := s.m.Config()
		found, ok, err := p.findBox(cfg)
		if err != nil {
			return err
		}
		if !ok {
			if err = p.addBox(ctx, r, s, cfg); err != nil {
				return orInterrupted(ctx, err)
			}
			if err = s.m.ReloadConfig(); err != nil {
				return err
			}
			cfg = s.m.Config()
			// The box may ask for more than the project does.
			if err = p.checkConfiguration(ctx, s, request(r), true); err != nil {
				return err
			}
			if found, ok, err = p.findBox(cfg); err != nil {
				return err
			}
			if !ok {
				return box.ErrNotFound.With("name", cfg.VM.Box.V)
			}
		}
		s.box = &found
		return nil
	})
}

// addBox adds the box of the configuration to the store.
func (p *provider) addBox(ctx context.Context, r *action.Run, s *session, cfg *config.Config) error {
	vm := &cfg.VM
	u := s.m.UI()
	name := vm.Box.V
	constraints := vm.BoxVersion.V
	u.Output(fmt.Sprintf("Box '%s' could not be found. Attempting to find and install...", name))
	u.Detail("Box Provider: " + strings.Join(p.kind.BoxFormats, ", "))
	shown := constraints
	if shown == "" {
		shown = ">= 0"
	}
	u.Detail("Box Version: " + shown)

	sources := vm.BoxURL.V
	if len(sources) == 0 {
		sources = []string{name}
	}
	tls, err := p.tls(cfg)
	if err != nil {
		return err
	}
	var sum download.Checksum
	if vm.BoxDownloadChecksum.V != "" {
		sum = download.Checksum{Type: vm.BoxDownloadChecksumType.V, Value: vm.BoxDownloadChecksum.V}
	}
	if _, err = p.Home.Ensure(downloadDir); err != nil {
		return fmt.Errorf("prepare the download directory: %w", err)
	}

	ctx, cancel := interruptible(ctx)
	defer cancel()
	ignore, _ := core.IgnoreDiskSpaceKey.Get(r)
	_, err = p.Boxes.Add(ctx, box.AddRequest{
		Sources:         sources,
		Name:            name,
		Version:         constraints,
		Providers:       p.kind.BoxFormats,
		Architecture:    vm.BoxArchitecture.Or(box.ArchAuto),
		Checksum:        sum,
		TLS:             tls,
		LocationTrusted: vm.BoxDownloadLocationTrusted.V,
		ServerURL:       vm.BoxServerURL.V,
		Report:          u.Info,
		Confirm: func(_ context.Context, short box.Shortage) (bool, error) {
			return confirmSpace(u, ignore, shortage{
				action: short.Action, need: short.Need, free: short.Free, path: short.Path,
			})
		},
	})
	// Another run may have added it in the meantime.
	if err != nil && !errors.Is(err, box.ErrAlreadyExists) {
		return fmt.Errorf("add the box %s: %w", name, err)
	}
	return nil
}

// tls returns the download settings of the box.
func (p *provider) tls(cfg *config.Config) (download.TLS, error) {
	vm := &cfg.VM
	out := download.TLS{Insecure: vm.BoxDownloadInsecure.V}
	for _, f := range []struct {
		to    *string
		value string
	}{
		{&out.CACert, vm.BoxDownloadCACert.V},
		{&out.CAPath, vm.BoxDownloadCAPath.V},
		{&out.ClientCert, vm.BoxDownloadClientCert.V},
	} {
		path, err := p.expand(f.value)
		if err != nil {
			return download.TLS{}, err
		}
		*f.to = path
	}
	return out, nil
}

// shortage is a disk that looks too small for what is about to be done.
type shortage struct {
	action     string
	need, free uint64
	path       string
}

// confirmSpace warns of a shortage and asks whether to go on (ADR-028). The
// answer is no unless the user says yes or asked to ignore it.
func confirmSpace(u interface {
	Warn(string)
	Ask(string) (string, error)
	Interactive() bool
}, ignore bool, s shortage,
) (bool, error) {
	u.Warn(fmt.Sprintf("Warning: not enough free disk space to %s: about %s needed, %s free at %s.",
		s.action, size(s.need), size(s.free), s.path))
	switch {
	case ignore:
		u.Warn("Continuing because of --ignore-disk-space.")
		return true, nil
	case !u.Interactive():
		u.Warn("Free some space, or pass --ignore-disk-space to continue anyway.")
		return false, nil
	}
	answer, err := u.Ask("Continue anyway? [y/N] ")
	if err != nil {
		return false, fmt.Errorf("ask about disk space: %w", err)
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes", nil
}

func size(n uint64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

// checkOutdated is Vagrant's BoxCheckOutdated: it says when there is a newer
// version of the box the machine was made from.
func (p *provider) checkOutdated() action.Step {
	return step("box_check_outdated", func(ctx context.Context, _ *action.Run, s *session) error {
		cfg := s.m.Config()
		if !p.takesBoxes() || !cfg.VM.BoxCheckUpdate.V {
			return nil
		}
		current, ok, err := p.machineBox(s)
		if err != nil || !ok {
			return err
		}
		if current.Version == "0" && current.MetadataURL == "" {
			return nil
		}
		return orInterrupted(ctx, p.reportOutdated(ctx, s, cfg, current))
	})
}

// machineBox returns the installed box the machine was made from, if it is
// still there.
func (p *provider) machineBox(s *session) (box.Box, bool, error) {
	if s.box != nil {
		return *s.box, true, nil
	}
	data, err := s.m.Data().ReadFile(core.BoxMetaFile)
	if errors.Is(err, fs.ErrNotExist) {
		return box.Box{}, false, nil
	}
	if err != nil {
		return box.Box{}, false, fmt.Errorf("read the box of the machine: %w", err)
	}
	var meta core.BoxMeta
	if err = json.Unmarshal(data, &meta); err != nil || meta.Name == "" || meta.Version == "" {
		s.m.UI().Warn("The record of the box of this machine cannot be read; not checking for a newer box.")
		return box.Box{}, false, nil
	}
	architecture := meta.Architecture
	if architecture == "" {
		architecture = box.ArchNone
	}
	found, ok, err := p.Boxes.Find(box.Query{
		Name: meta.Name, Providers: []string{meta.Provider}, Version: "= " + meta.Version, Architecture: architecture,
	})
	if err != nil {
		return box.Box{}, false, fmt.Errorf("find the box of the machine: %w", err)
	}
	return found, ok, nil
}

// reportOutdated asks the catalog, at most once an hour, and the store.
func (p *provider) reportOutdated(ctx context.Context, s *session, cfg *config.Config, current box.Box) error {
	u := s.m.UI()
	u.Output(fmt.Sprintf("Checking if box '%s' version '%s' is up to date...", current.Name, current.Version))
	tls, err := p.tls(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := interruptible(ctx)
	defer cancel()

	var update box.Update
	if current.MetadataURL != "" {
		update, err = p.Boxes.CheckUpdate(ctx, box.UpdateRequest{
			Box: current, Constraints: cfg.VM.BoxVersion.V, Automatic: true,
			TLS: tls, LocationTrusted: cfg.VM.BoxDownloadLocationTrusted.V,
		})
	}
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return fmt.Errorf("check for a newer box: %w", err)
	case errors.Is(err, box.ErrMetadataDownload):
		u.Warn("There was a problem while downloading the metadata for your box\n" +
			"to check for updates. This is not an error, since it is usually due\n" +
			"to temporary network problems. This is just a warning. The problem\n" +
			"encountered was:\n\n" + err.Error())
	case errors.Is(err, box.ErrMetadataMalformed), errors.Is(err, box.ErrMetadataMalformedVersion):
		u.Warn("The metadata of the box is malformed; not checking for updates.")
	default:
		return fmt.Errorf("check for a newer box: %w", err)
	}

	newer := []string{"> " + current.Version}
	if c := strings.TrimSpace(cfg.VM.BoxVersion.V); c != "" {
		newer = append([]string{c}, newer...)
	}
	architecture := current.Architecture
	if architecture == "" {
		architecture = box.ArchNone
	}
	local, installed, err := p.Boxes.Find(box.Query{
		Name: current.Name, Providers: []string{current.Provider},
		Version: strings.Join(newer, ", "), Architecture: architecture,
	})
	if err != nil {
		return fmt.Errorf("look for a newer box: %w", err)
	}

	switch {
	case update.Available && (!installed || older(local.Version, update.Version)):
		u.Warn(fmt.Sprintf("A newer version of the box '%s' for provider '%s' is\n"+
			"available! You currently have version '%s'. The latest is version\n"+
			"'%s'. Run `vgo box update` to update.", current.Name, current.Provider, current.Version, update.Version))
	case installed:
		u.Warn(fmt.Sprintf("A newer version of the box '%s' is available and already\n"+
			"installed, but your machine is running against version\n"+
			"'%s'. To update to version '%s',\n"+
			"destroy and recreate your machine.", current.Name, current.Version, local.Version))
	}
	return nil
}

func older(a, b string) bool {
	va, errA := version.Parse(a)
	vb, errB := version.Parse(b)
	return errA == nil && errB == nil && va.Compare(vb) < 0
}

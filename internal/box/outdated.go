// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package box

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/NoobforAl/vgo/internal/download"
)

// updateInterval is how long an automatic update check is not repeated.
const updateInterval = time.Hour

// UpdateRequest asks whether the catalog has a newer box.
type UpdateRequest struct {
	Box Box
	// Constraints are those of config.vm.box_version.
	Constraints string
	// Automatic skips a box that was checked within the last hour.
	Automatic       bool
	TLS             download.TLS
	LocationTrusted bool
}

// Update is the answer to an UpdateRequest.
type Update struct {
	// Skipped means that no check was made: it was done recently.
	Skipped   bool
	Available bool
	// Name is the box's name in the catalog.
	Name     string
	Version  string
	Provider CatalogProvider
}

// CheckUpdate asks the catalog the box came from for a newer version with the
// same provider and architecture.
func (s *Store) CheckUpdate(ctx context.Context, req UpdateRequest) (Update, error) {
	b := req.Box
	if b.MetadataURL == "" {
		return Update{}, ErrUpdateNoMetadata.With("name", b.Name)
	}
	constraints, err := parseConstraints(req.Constraints)
	if err != nil {
		return Update{}, err
	}
	newer, err := parseConstraints("> " + b.Version)
	if err != nil {
		return Update{}, err
	}
	requested := b.Architecture
	if requested == "" {
		requested = ArchAuto
	}
	arch, err := s.selectArch(requested)
	if err != nil {
		return Update{}, err
	}
	if req.Automatic {
		due, failed := s.markChecked(b)
		if failed != nil || !due {
			return Update{Skipped: !due}, failed
		}
	}
	catalog, err := s.loadCatalog(ctx, req)
	if err != nil {
		return Update{}, err
	}
	// The newest version that meets both sets of constraints.
	for _, v := range catalog.newestFirst() {
		if !v.meets(constraints) || !v.meets(newer) || !v.supports([]string{b.Provider}, arch) {
			continue
		}
		p, ok := v.provider(b.Provider, arch)
		if !ok || !catalog.compatible(b.Version, v.Version, b.Provider, arch) {
			break
		}
		return Update{Available: true, Name: catalog.Name, Version: v.Version, Provider: p}, nil
	}
	return Update{Name: catalog.Name}, nil
}

// markChecked notes the time of an automatic check, and reports whether one is
// due.
func (s *Store) markChecked(b Box) (bool, error) {
	dir, err := s.boxPath(b)
	if err != nil {
		return false, err
	}
	marker := filepath.Join(dir, updateCheckFile)
	now := time.Now()
	if info, err := os.Stat(marker); err == nil && now.Sub(info.ModTime()) < updateInterval {
		return false, nil
	}
	if _, err := s.home.Ensure(); err != nil {
		return false, fmt.Errorf("note the update check: %w", err)
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		return false, fmt.Errorf("note the update check: %w", err)
	}
	return true, nil
}

// loadCatalog reads the metadata of the catalog a box came from.
func (s *Store) loadCatalog(ctx context.Context, req UpdateRequest) (*Catalog, error) {
	failed := func(cause error) error {
		return ErrMetadataDownload.With("message", scrub(cause.Error())).Wrap(ctx.Err())
	}
	src, err := s.classifyURL(req.Box.MetadataURL)
	if err != nil {
		return nil, failed(err)
	}
	var data []byte
	if src.kind == sourceRemote {
		a := &adder{store: s, req: AddRequest{TLS: req.TLS, LocationTrusted: req.LocationTrusted}}
		data, err = a.get(ctx, src.value)
	} else {
		data, _, err = readDocument(src.value)
	}
	if err != nil {
		return nil, failed(err)
	}
	return ParseCatalog(data)
}

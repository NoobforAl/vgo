// Package box is the store of installed boxes (ARCHITECTURE section 7): it
// finds, adds, removes, verifies and repackages them, and reads the catalog
// metadata they come from.
//
// Boxes live in <home>/boxes/<name>/<version>/[<architecture>/]<provider>/.
// Listing and finding only read. Adding is atomic: a box is unpacked into a
// temporary directory of the store and renamed into place.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package box

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/download"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
	"github.com/NoobforAl/vgo/internal/version"
)

const (
	boxesDir        = "boxes"
	metadataFile    = "metadata.json"
	infoFile        = "info.json"
	metadataURLFile = "metadata_url"
	checksumsFile   = "vgo-checksums.json"
	updateCheckFile = "box_update_check"
	// MasterFile is where the VirtualBox provider records, in the directory of a
	// box, the machine that linked clones of the box are made from.
	MasterFile = "virtualbox_master.json"
	// storeLock guards changes to the store.
	storeLock = "boxes"
)

// Fetcher gets files from HTTP servers. download.Manager is one.
type Fetcher interface {
	Fetch(ctx context.Context, req download.Request) (download.Result, error)
	Get(ctx context.Context, req download.Request, limit int64) ([]byte, http.Header, string, error)
	Remove(res download.Result) error
}

// Options builds a Store.
type Options struct {
	Home     *state.Home
	Platform platform.Platform
	// Fetcher is needed only to reach HTTP servers.
	Fetcher Fetcher
	// Progress shows unpacking and repackaging. Nil shows nothing.
	Progress ui.Progress
}

// Store is the box store of one home directory. It is safe for use by several
// goroutines and processes.
type Store struct {
	home     *state.Home
	platform platform.Platform
	fetcher  Fetcher
	progress ui.Progress
}

// New returns the store. It reads and writes nothing.
func New(o Options) *Store {
	if o.Progress == nil {
		o.Progress = ui.Discard
	}
	return &Store{home: o.Home, platform: o.Platform, fetcher: o.Fetcher, progress: o.Progress}
}

// Box is one installed box.
type Box struct {
	Name     string
	Version  string
	Provider string
	// Architecture is empty for a box stored without one.
	Architecture string
	Dir          string
	// MetadataURL is the catalog the name was added from, if any. It may hold
	// credentials: scrub it before showing it.
	MetadataURL string
}

// Metadata reads the box's metadata.json, which must name a provider.
func (b Box) Metadata() (map[string]any, error) {
	data, err := os.ReadFile(filepath.Join(b.Dir, metadataFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrMetadataFileNotFound.With("name", b.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("read the metadata of box %s: %w", b.Name, err)
	}
	return parseBoxMetadata(b.Name, data)
}

func parseBoxMetadata(name string, data []byte) (map[string]any, error) {
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil || m == nil {
		return nil, ErrMetadataCorrupted.With("name", name).Wrap(err)
	}
	if p, ok := m["provider"].(string); !ok || p == "" {
		return nil, ErrMetadataMissingFields.With("name", name)
	}
	return m, nil
}

// Info reads the optional info.json of the box. Without one it returns nil.
func (b Box) Info() (map[string]any, error) {
	data, err := os.ReadFile(filepath.Join(b.Dir, infoFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the information of box %s: %w", b.Name, err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse %s of box %s: %w", infoFile, b.Name, err)
	}
	return m, nil
}

// root returns the directory of the boxes, which may not exist yet.
func (s *Store) root() string { return filepath.Join(s.home.Dir(), boxesDir) }

// dirNames returns the names of the directories in dir, without the hidden
// ones. A missing directory has none.
func dirNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", dir, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return info.Mode().IsRegular()
}

func readMetadataURL(nameDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(nameDir, metadataURLFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the catalog address: %w", err)
	}
	return strings.TrimSpace(string(data)), nil
}

// versionBoxes returns the boxes in one version directory. A directory holding
// metadata.json is a provider; any other is an architecture.
func versionBoxes(versionDir string) ([]Box, error) {
	children, err := dirNames(versionDir)
	if err != nil {
		return nil, err
	}
	var found []Box
	for _, child := range children {
		dir := filepath.Join(versionDir, child)
		if isFile(filepath.Join(dir, metadataFile)) {
			found = append(found, Box{Provider: child, Dir: dir})
			continue
		}
		providers, err := dirNames(dir)
		if err != nil {
			return nil, err
		}
		for _, p := range providers {
			if isFile(filepath.Join(dir, p, metadataFile)) {
				found = append(found, Box{Provider: p, Architecture: child, Dir: filepath.Join(dir, p)})
			}
		}
	}
	return found, nil
}

// List returns every installed box, ordered by name, provider, version and
// architecture, and a warning for each entry that had to be left out.
func (s *Store) List() (boxes []Box, warnings []string, err error) {
	if err = s.home.Check(); err != nil {
		return nil, nil, fmt.Errorf("list the boxes: %w", err)
	}
	names, err := dirNames(s.root())
	if err != nil {
		return nil, nil, err
	}
	for _, dir := range names {
		found, warned, err := s.nameBoxes(dir)
		if err != nil {
			return nil, nil, err
		}
		boxes, warnings = append(boxes, found...), append(warnings, warned...)
	}
	slices.SortFunc(boxes, compareBoxes)
	return boxes, warnings, nil
}

// nameBoxes returns the boxes below one name directory.
func (s *Store) nameBoxes(dir string) (boxes []Box, warnings []string, err error) {
	nameDir := filepath.Join(s.root(), dir)
	name := decodeName(dir)
	url, err := readMetadataURL(nameDir)
	if err != nil {
		return nil, nil, err
	}
	versions, err := dirNames(nameDir)
	if err != nil {
		return nil, nil, err
	}
	for _, v := range versions {
		if !validVersion(v) {
			warnings = append(warnings, fmt.Sprintf("Invalid version '%s' for '%s', ignoring...", v, name))
			continue
		}
		found, err := versionBoxes(filepath.Join(nameDir, v))
		if err != nil {
			return nil, nil, err
		}
		for _, b := range found {
			b.Name, b.Version, b.MetadataURL = name, v, url
			boxes = append(boxes, b)
		}
	}
	return boxes, warnings, nil
}

func compareVersions(a, b string) int {
	// Both passed validVersion, so neither can fail to parse.
	va, errA := version.Parse(a)
	vb, errB := version.Parse(b)
	if errA != nil || errB != nil {
		return strings.Compare(a, b)
	}
	return cmp.Or(va.Compare(vb), strings.Compare(a, b))
}

func compareBoxes(a, b Box) int {
	return cmp.Or(
		strings.Compare(a.Name, b.Name),
		strings.Compare(a.Provider, b.Provider),
		compareVersions(a.Version, b.Version),
		strings.Compare(a.Architecture, b.Architecture),
	)
}

// parseConstraints is version.ParseRequirement, except that nothing means any
// version.
func parseConstraints(constraints string) (version.Requirement, error) {
	if strings.TrimSpace(constraints) == "" {
		return version.Requirement{}, nil
	}
	r, err := version.ParseRequirement(constraints)
	if err != nil {
		return r, ErrVersionInvalid.With("version", constraints).Wrap(err)
	}
	return r, nil
}

// Query says which box is wanted.
type Query struct {
	Name string
	// Providers are acceptable ones, the preferred first. None means any.
	Providers []string
	// Version holds constraints such as ">= 1.0, < 2". Empty means any.
	Version string
	// Architecture is ArchAuto (or empty), ArchNone or a name.
	Architecture string
}

// Find returns the newest installed box that matches. The second result is
// false when there is none.
func (s *Store) Find(q Query) (Box, bool, error) {
	req, err := parseConstraints(q.Version)
	if err != nil {
		return Box{}, false, err
	}
	arch, err := s.selectArch(q.Architecture)
	if err != nil {
		return Box{}, false, err
	}
	dir, err := encodeName(s.platform.OS, q.Name)
	if err != nil {
		return Box{}, false, err
	}
	if err = s.home.Check(); err != nil {
		return Box{}, false, fmt.Errorf("find box %s: %w", q.Name, err)
	}
	boxes, _, err := s.nameBoxes(dir)
	if err != nil {
		return Box{}, false, err
	}
	var matches []Box
	for _, b := range boxes {
		v, err := version.Parse(b.Version)
		if err != nil || !req.Check(v) {
			continue
		}
		if len(q.Providers) > 0 && !slices.Contains(q.Providers, b.Provider) {
			continue
		}
		if b.Architecture == arch.name || arch.auto && b.Architecture == "" {
			matches = append(matches, b)
		}
	}
	if len(matches) == 0 {
		return Box{}, false, nil
	}
	// Newest version, then the preferred provider, then the exact architecture.
	best := slices.MinFunc(matches, func(a, b Box) int {
		return cmp.Or(
			compareVersions(b.Version, a.Version),
			cmp.Compare(slices.Index(q.Providers, a.Provider), slices.Index(q.Providers, b.Provider)),
			strings.Compare(a.Provider, b.Provider),
			strings.Compare(b.Architecture, a.Architecture),
		)
	})
	best.Name = q.Name
	if _, err := best.Metadata(); err != nil {
		return Box{}, false, err
	}
	return best, true, nil
}

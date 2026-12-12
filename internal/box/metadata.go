// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package box

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/version"
)

// maxMetadata is the largest catalog document that is read.
const maxMetadata = 20 << 20

// unknownArch marks a catalog entry that names no real architecture.
const unknownArch = "unknown"

// Catalog is the metadata document of one box: its versions and the files that
// hold them.
type Catalog struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Versions    []CatalogVersion `json:"versions"`
}

// CatalogVersion is one version of a box in a catalog.
type CatalogVersion struct {
	Version   string            `json:"version"`
	Providers []CatalogProvider `json:"providers"`
}

// CatalogProvider is the file of one provider and architecture.
type CatalogProvider struct {
	Name         string `json:"name"`
	URL          string `json:"url"`
	Checksum     string `json:"checksum"`
	ChecksumType string `json:"checksum_type"`
	Architecture string `json:"architecture"`
	// DefaultArchitecture is nil in catalogs that know no architectures.
	DefaultArchitecture *bool `json:"default_architecture"`
	// Size is the size of the file in bytes, when the catalog says it.
	Size int64 `json:"size"`
}

func (p CatalogProvider) isDefault() bool {
	return p.DefaultArchitecture != nil && *p.DefaultArchitecture
}

// ParseCatalog reads a metadata document. The versions come out oldest first;
// of two entries for one version the last wins.
func ParseCatalog(data []byte) (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, ErrMetadataMalformed.With("error", err.Error()).Wrap(err)
	}
	byVersion := map[string]CatalogVersion{}
	var order []string
	for _, v := range c.Versions {
		parsed, err := version.Parse(v.Version)
		v.Version = strings.TrimSpace(v.Version)
		if err != nil || !validVersion(v.Version) {
			return nil, ErrMetadataMalformedVersion.With("version", v.Version).Wrap(err)
		}
		key := parsed.String()
		if _, seen := byVersion[key]; !seen {
			order = append(order, key)
		}
		byVersion[key] = v
	}
	c.Versions = make([]CatalogVersion, len(order))
	for i, key := range order {
		c.Versions[i] = byVersion[key]
	}
	slices.SortStableFunc(c.Versions, func(a, b CatalogVersion) int { return compareVersions(a.Version, b.Version) })
	return &c, nil
}

// provider picks the entry of a provider for an architecture, by Vagrant's
// rules: the exact one; for "auto" also the default of unknown architecture,
// and for none the default; else the only entry of an old catalog.
func (v CatalogVersion) provider(name string, arch archSelector) (CatalogProvider, bool) {
	var named []CatalogProvider
	for _, p := range v.Providers {
		if p.Name == name {
			named = append(named, p)
		}
	}
	if len(named) == 0 {
		return CatalogProvider{}, false
	}
	first := func(match func(CatalogProvider) bool) (CatalogProvider, bool) {
		if i := slices.IndexFunc(named, match); i >= 0 {
			return named[i], true
		}
		return CatalogProvider{}, false
	}
	if arch.name != "" {
		p, ok := first(func(p CatalogProvider) bool { return p.Architecture == arch.name })
		if ok || !arch.auto {
			return p, ok
		}
	}
	if arch.auto {
		if p, ok := first(func(p CatalogProvider) bool { return p.Architecture == unknownArch && p.isDefault() }); ok {
			return p, true
		}
	} else if arch.name == "" {
		if p, ok := first(CatalogProvider.isDefault); ok {
			return p, true
		}
	}
	if len(named) == 1 && named[0].DefaultArchitecture == nil {
		return named[0], true
	}
	return CatalogProvider{}, false
}

// providerNames returns the providers usable with the architecture, sorted.
func (v CatalogVersion) providerNames(arch archSelector) []string {
	var names []string
	for _, p := range v.Providers {
		if _, ok := v.provider(p.Name, arch); ok || arch == (archSelector{}) {
			names = append(names, p.Name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// supports reports whether the version has one of the providers for the
// architecture. No providers means any.
func (v CatalogVersion) supports(providers []string, arch archSelector) bool {
	names := v.providerNames(arch)
	if len(providers) == 0 {
		return len(names) > 0
	}
	return slices.ContainsFunc(names, func(n string) bool { return slices.Contains(providers, n) })
}

// anyVersion is the requirement every version meets.
var anyVersion version.Requirement

// meets reports whether the version satisfies the constraints.
func (v CatalogVersion) meets(req version.Requirement) bool {
	parsed, err := version.Parse(v.Version)
	return err == nil && req.Check(parsed)
}

func (c *Catalog) newestFirst() []CatalogVersion {
	versions := slices.Clone(c.Versions)
	slices.Reverse(versions)
	return versions
}

// best returns the newest version that meets the constraints and supports one
// of the providers.
func (c *Catalog) best(req version.Requirement, providers []string, arch archSelector) (CatalogVersion, bool) {
	for _, v := range c.newestFirst() {
		if v.meets(req) && v.supports(providers, arch) {
			return v, true
		}
	}
	return CatalogVersion{}, false
}

// versionsWith returns the versions that support one of the providers, newest
// first, for error messages.
func (c *Catalog) versionsWith(providers []string, arch archSelector) string {
	var found []string
	for _, v := range slices.Backward(c.Versions) {
		if v.supports(providers, arch) {
			found = append(found, v.Version)
		}
	}
	return strings.Join(found, ", ")
}

// compatible reports whether moving from current to next keeps the box usable:
// it must not fall back from a known architecture to an unknown one.
func (c *Catalog) compatible(current, next, provider string, arch archSelector) bool {
	if compareVersions(next, current) <= 0 {
		return false
	}
	find := func(ver string) (CatalogProvider, bool) {
		req, err := parseConstraints("= " + ver)
		if err != nil {
			return CatalogProvider{}, false
		}
		v, ok := c.best(req, []string{provider}, arch)
		if !ok {
			return CatalogProvider{}, false
		}
		return v.provider(provider, arch)
	}
	old, ok := find(current)
	if !ok {
		return true
	}
	upgraded, ok := find(next)
	if !ok {
		return false
	}
	return upgraded.Architecture != unknownArch || old.Architecture == unknownArch
}

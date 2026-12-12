// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package box

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	store "github.com/NoobforAl/vgo/internal/box"
)

const (
	listBanner      = "list [options]"
	pruneBanner     = "prune [options]"
	removeBanner    = "remove <name>"
	repackageBanner = "repackage <name> <provider> <version>"

	noBoxes = `There are no installed boxes! Use "vgo box add" to add some.`
)

func list(_ context.Context, s *session) (int, error) {
	fs := pflag.NewFlagSet("box list", pflag.ContinueOnError)
	info := fs.BoolP("box-info", "i", false, "Displays additional information about the boxes")
	args, done, err := s.parse(fs, listBanner)
	if err != nil || done {
		return exit(err), err
	}
	if len(args) != 0 {
		return 1, invalid(listBanner)
	}
	boxes, err := s.all()
	if err != nil {
		return 1, err
	}
	if len(boxes) == 0 {
		s.inv.UI.Warn(noBoxes)
		return 0, nil
	}
	s.show(boxes, *info)
	return 0, nil
}

// all lists the installed boxes and warns about what had to be left out.
func (s *session) all() ([]store.Box, error) {
	boxes, warnings, err := s.store.List()
	if err != nil {
		return nil, err //nolint:wrapcheck // already a message for the user
	}
	for _, w := range warnings {
		s.inv.UI.Warn("Warning: " + w)
	}
	return boxes, nil
}

// show prints one line for each name, provider and version.
func (s *session) show(boxes []store.Box, details bool) {
	width := 0
	for _, b := range boxes {
		width = max(width, len(b.Name))
	}
	ui := s.inv.UI
	for i, b := range boxes {
		ui.Machine("box-name", b.Name)
		ui.Machine("box-provider", b.Provider)
		ui.Machine("box-version", b.Version)
		architecture := b.Architecture
		if architecture == "" {
			architecture = "n/a"
		}
		ui.Machine("box-architecture", architecture)

		if i == 0 || !sameRelease(boxes[i-1], b) {
			var architectures []string
			for _, other := range boxes {
				if sameRelease(other, b) && other.Architecture != "" {
					architectures = append(architectures, other.Architecture)
				}
			}
			meta := []string{b.Provider, b.Version}
			if len(architectures) > 0 {
				slices.Sort(architectures)
				meta = append(meta, "("+strings.Join(slices.Compact(architectures), ", ")+")")
			}
			ui.Info(fmt.Sprintf("%-*s (%s)", width, b.Name, strings.Join(meta, ", ")))
		}

		info, err := b.Info()
		if err != nil {
			ui.Warn(fmt.Sprintf("Warning: the info.json of %s cannot be read: %v", describe(b), err))
			continue
		}
		for _, key := range slices.Sorted(maps.Keys(info)) {
			value := fmt.Sprint(info[key])
			ui.Machine("box-info", key, value)
			if details {
				ui.Info("  - " + key + ": " + value)
			}
		}
	}
}

func sameRelease(a, b store.Box) bool {
	return a.Name == b.Name && a.Provider == b.Provider && a.Version == b.Version
}

func prune(ctx context.Context, s *session) (int, error) {
	fs := pflag.NewFlagSet("box prune", pflag.ContinueOnError)
	provider := fs.StringP("provider", "p", "", "Only the boxes of this provider")
	dryRun := fs.BoolP("dry-run", "n", false, "Only print the boxes that would be removed")
	name := fs.String("name", "", "Only the box with this name")
	var r removal
	fs.BoolVarP(&r.force, "force", "f", false, "Remove without confirmation even when the box is in use")
	fs.BoolVarP(&r.keep, "keep-active-boxes", "k", false, "Keep the boxes that are in use, without asking")
	args, done, err := s.parse(fs, pruneBanner)
	if err != nil || done {
		return exit(err), err
	}
	if len(args) != 0 {
		return 1, invalid(pruneBanner)
	}
	keep, old, err := s.store.Prunable(*name, *provider)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	ui := s.inv.UI
	if len(keep) == 0 {
		ui.Warn("No installed box matches.")
		return 0, nil
	}
	ui.Info("The following boxes will be kept...")
	s.show(keep, false)
	ui.Info("")
	ui.Info("Checking for older boxes...")
	for _, b := range old {
		if *dryRun {
			ui.Info("Would remove " + describe(b))
			continue
		}
		if err := s.deleteUnused(ctx, b, r); err != nil {
			return 1, err
		}
	}
	if len(old) == 0 {
		ui.Info("No old versions of boxes to remove...")
	}
	return 0, nil
}

func (s *session) delete(ctx context.Context, b store.Box) error {
	s.inv.UI.Info("Removing box " + describe(b) + "...")
	if err := s.store.Remove(ctx, b); err != nil {
		return err //nolint:wrapcheck // already a message for the user
	}
	return nil
}

func remove(ctx context.Context, s *session) (int, error) {
	var req store.RemoveRequest
	fs := pflag.NewFlagSet("box remove", pflag.ContinueOnError)
	force := fs.BoolP("force", "f", false, "Remove without confirmation even when the box is in use")
	fs.StringVarP(&req.Architecture, "architecture", "a", "", "The architecture of the box to remove")
	fs.StringVar(&req.Provider, "provider", "", "The provider of the box to remove")
	fs.StringVar(&req.Version, "box-version", "", "The version of the box to remove")
	fs.BoolVar(&req.AllVersions, "all", false, "Remove all available versions of the box")
	fs.BoolVar(&req.AllProviders, "all-providers", false, "Remove all providers within a version of the box")
	fs.BoolVar(&req.AllArchitectures, "all-architectures", false, "Remove all architectures of a provider")
	args, done, err := s.parse(fs, removeBanner)
	if err != nil || done {
		return exit(err), err
	}
	switch {
	case len(args) == 1:
	case len(args) == 2 && req.Provider == "":
		s.inv.UI.Warn("Warning: the second argument of \"box remove\" is deprecated; use --provider.")
		req.Provider = args[1]
	default:
		return 1, invalid(removeBanner)
	}
	req.Name = args[0]
	boxes, err := s.store.Select(req)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	for _, b := range boxes {
		if err := s.deleteUnused(ctx, b, removal{force: *force}); err != nil {
			return 1, err
		}
	}
	return 0, nil
}

func repackage(ctx context.Context, s *session) (int, error) {
	args, done, err := s.parse(pflag.NewFlagSet("box repackage", pflag.ContinueOnError), repackageBanner)
	if err != nil || done {
		return exit(err), err
	}
	if len(args) != 3 {
		return 1, invalid(repackageBanner)
	}
	name, provider, version := args[0], args[1], args[2]
	found, ok, err := s.store.Find(store.Query{Name: name, Providers: []string{provider}, Version: "= " + version})
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	if !ok {
		return 1, store.ErrNotFoundWithProviderAndVersion.
			With("name", name).With("provider", provider).With("version", version)
	}
	cwd, err := s.inv.Platform.Getwd()
	if err != nil {
		return 1, fmt.Errorf("find the working directory: %w", err)
	}
	out := filepath.Join(cwd, "package.box")
	if err := s.store.Repackage(ctx, found, out); err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	s.inv.UI.Info("Repackaged " + describe(found) + " into " + out)
	return 0, nil
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package box

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	store "github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/download"
	"github.com/NoobforAl/vgo/internal/state"
)

const (
	outdatedBanner = "outdated [options] [name...]"
	updateBanner   = "update [options] [name...]"
)

var (
	errMachine = apperr.New("machine_not_found",
		"The machine with the name '%{name}' was not found configured for this Vagrant environment.").
		WithClass("Vagrant::Errors::MachineNotFound")
	errSeveral = apperr.New("box_update_ambiguous",
		"The box '%{name}' is installed with several %{what}: %{values}. Choose one with --%{flag}.")
)

func outdated(ctx context.Context, s *session) (int, error) {
	fs := pflag.NewFlagSet("box outdated", pflag.ContinueOnError)
	global := fs.Bool("global", false, "Check all installed boxes")
	// Every check asked for here is a fresh one.
	fs.BoolP("force", "f", false, "Force checks for latest box updates")
	tls := tlsFlags(fs)
	args, done, err := s.parse(fs, outdatedBanner)
	if err != nil || done {
		return exit(err), err
	}
	var wanted []wantedBox
	switch {
	case *global && len(args) > 0:
		return 1, invalid(outdatedBanner)
	case *global:
		boxes, listErr := s.all()
		if listErr != nil {
			return 1, listErr
		}
		if len(boxes) == 0 {
			s.inv.UI.Warn(noBoxes)
		}
		for _, b := range newest(boxes) {
			wanted = append(wanted, wantedBox{box: b, tls: *tls})
		}
	default:
		if wanted, err = s.projectBoxes(args, "", *tls); err != nil {
			return 1, err
		}
	}
	for _, w := range wanted {
		if err := s.report(ctx, w); err != nil {
			return 1, err
		}
	}
	return 0, nil
}

// report says whether one box has a newer version. A catalog that cannot be
// read is reported and does not stop the other checks.
func (s *session) report(ctx context.Context, w wantedBox) error {
	b := w.box
	label := fmt.Sprintf("* '%s' for '%s'", b.Name, b.Provider)
	update, err := s.store.CheckUpdate(ctx, store.UpdateRequest{Box: b, Constraints: w.constraints, TLS: w.tls})
	switch {
	case errors.Is(err, store.ErrUpdateNoMetadata):
		s.inv.UI.Output(label + " was not added from a catalog, so it has no version information")
	case ctx.Err() != nil:
		return err //nolint:wrapcheck // already a message for the user
	case err != nil:
		s.inv.UI.Error(label + ": " + err.Error())
	case update.Available:
		s.inv.UI.Warn(fmt.Sprintf("%s is outdated! Current: %s. Latest: %s", label, b.Version, update.Version))
	default:
		s.inv.UI.Success(fmt.Sprintf("%s is up to date (v%s)", label, b.Version))
	}
	return nil
}

func update(ctx context.Context, s *session) (int, error) {
	fs := pflag.NewFlagSet("box update", pflag.ContinueOnError)
	name := fs.String("box", "", "Update a specific box")
	architecture := fs.String("architecture", "", "Update the box with this architecture")
	provider := fs.String("provider", "", "Update the box with this provider")
	force := fs.BoolP("force", "f", false, "Overwrite an existing box if it exists")
	ignoreSpace := fs.Bool("ignore-disk-space", false, "Continue even if the disk looks too small")
	tls := tlsFlags(fs)
	args, done, err := s.parse(fs, updateBanner)
	if err != nil || done {
		return exit(err), err
	}
	var wanted []wantedBox
	switch {
	case *name != "" && len(args) > 0, *name == "" && *architecture != "":
		return 1, invalid(updateBanner)
	case *name != "":
		b, findErr := s.installed(*name, *provider, *architecture)
		if findErr != nil {
			return 1, findErr
		}
		wanted = []wantedBox{{box: b, tls: *tls}}
	default:
		if wanted, err = s.projectBoxes(args, *provider, *tls); err != nil {
			return 1, err
		}
	}
	if err = s.prepare(); err != nil {
		return 1, err
	}
	for _, w := range wanted {
		if err := s.updateOne(ctx, w, *force, *ignoreSpace); err != nil {
			return 1, err
		}
	}
	return 0, nil
}

func (s *session) updateOne(ctx context.Context, w wantedBox, force, ignoreSpace bool) error {
	ui := s.inv.UI
	b := w.box
	ui.Output("Checking for updates to '" + b.Name + "'")
	ui.Detail("Latest installed version: " + b.Version)
	if w.constraints != "" {
		ui.Detail("Version constraints: " + w.constraints)
	}
	ui.Detail("Provider: " + b.Provider)

	found, err := s.store.CheckUpdate(ctx, store.UpdateRequest{Box: b, Constraints: w.constraints, TLS: w.tls})
	if errors.Is(err, store.ErrUpdateNoMetadata) {
		ui.Warn(err.Error())
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck // already a message for the user
	}
	if !found.Available {
		ui.Success(fmt.Sprintf("Box '%s' (v%s) is running the latest version.", b.Name, b.Version))
		return nil
	}
	// A machine made from an older box can find the newer one already here.
	if !force {
		have := store.Query{
			Name: b.Name, Providers: []string{b.Provider},
			Version: "= " + found.Version, Architecture: found.Provider.Architecture,
		}
		if have.Architecture == "" {
			have.Architecture = store.ArchNone
		}
		_, ok, findErr := s.store.Find(have)
		if findErr != nil {
			return findErr //nolint:wrapcheck // already a message for the user
		}
		if ok {
			ui.Success(fmt.Sprintf("Box '%s' (v%s) is already installed. A machine made from v%s keeps it "+
				"until it is destroyed and brought up again.", b.Name, found.Version, b.Version))
			return nil
		}
	}
	ui.Output(fmt.Sprintf("Updating '%s' with provider '%s' from version '%s' to '%s'...",
		b.Name, b.Provider, b.Version, found.Version))
	req := store.AddRequest{
		Sources:      []string{b.MetadataURL},
		Name:         b.Name,
		Version:      "= " + found.Version,
		Providers:    []string{b.Provider},
		Architecture: found.Provider.Architecture,
		Force:        force,
		TLS:          w.tls,
	}
	s.interact(&req, ignoreSpace)
	added, err := s.store.Add(ctx, req)
	if err != nil {
		return err //nolint:wrapcheck // already a message for the user
	}
	ui.Success("Successfully added box " + describe(added) + "!")
	return nil
}

// wantedBox is an installed box to check, and how.
type wantedBox struct {
	box         store.Box
	constraints string
	tls         download.TLS
}

// newest keeps the last version of each name, provider and architecture of a
// list that is ordered by version.
func newest(boxes []store.Box) []store.Box {
	out := make([]store.Box, 0, len(boxes))
	at := map[[3]string]int{}
	for _, b := range boxes {
		key := [3]string{b.Name, b.Provider, b.Architecture}
		if i, ok := at[key]; ok {
			out[i] = b
			continue
		}
		at[key] = len(out)
		out = append(out, b)
	}
	return out
}

// installed returns the newest installed box of a name, which must leave only
// one provider and architecture to choose from.
func (s *session) installed(name, provider, architecture string) (store.Box, error) {
	boxes, err := s.all()
	if err != nil {
		return store.Box{}, err
	}
	var matching []store.Box
	for _, b := range boxes {
		if b.Name == name && (provider == "" || b.Provider == provider) &&
			(architecture == "" || b.Architecture == architecture) {
			matching = append(matching, b)
		}
	}
	if len(matching) == 0 {
		return store.Box{}, store.ErrNotFound.With("name", name)
	}
	if values := distinct(matching, func(b store.Box) string { return b.Provider }); len(values) > 1 {
		return store.Box{}, errSeveral.With("name", name).With("what", "providers").
			With("values", strings.Join(values, ", ")).With("flag", "provider")
	}
	latest := newest(matching)
	if values := distinct(latest, func(b store.Box) string { return b.Architecture }); len(values) > 1 {
		return store.Box{}, errSeveral.With("name", name).With("what", "architectures").
			With("values", strings.Join(values, ", ")).With("flag", "architecture")
	}
	return latest[len(latest)-1], nil
}

func distinct(boxes []store.Box, field func(store.Box) string) []string {
	var out []string
	for _, b := range boxes {
		out = append(out, field(b))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// projectBoxes returns the installed boxes of the machines of the project. A
// machine that exists has its own provider and the box it was made from; the
// others have the provider asked for, or the default one.
func (s *session) projectBoxes(names []string, provider string, tls download.TLS) ([]wantedBox, error) {
	loaded, err := load.Load(s.inv.Platform, s.inv.PluginTypes)
	if loaded != nil {
		for _, value := range loaded.Sensitive {
			s.inv.Scrubber.Add(value)
		}
	}
	if err != nil || loaded == nil {
		return nil, err //nolint:wrapcheck // already a message for the user
	}
	machines := loaded.Env.Machines
	if len(names) > 0 {
		machines = nil
		for _, name := range names {
			i := slices.IndexFunc(loaded.Env.Machines, func(m *config.Machine) bool { return m.Name == name })
			if i < 0 {
				return nil, errMachine.With("name", name)
			}
			machines = append(machines, loaded.Env.Machines[i])
		}
	}
	stored, err := state.NewProject(s.inv.Platform, loaded.Root)
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the directory
	}
	refs, err := stored.Machines()
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the directory
	}
	fallback := provider
	if fallback == "" {
		fallback = s.inv.Platform.Getenv("VAGRANT_DEFAULT_PROVIDER")
	}
	if fallback == "" {
		fallback = load.DefaultProvider
	}

	// The provider of each machine that exists.
	exists := map[string]string{}
	for _, r := range refs {
		exists[r.Name] = r.Provider
	}

	var out []wantedBox
	seen := map[string]bool{}
	for _, m := range machines {
		ui := s.inv.UI.Prefixed(m.Name)
		actual, meta, recorded := fallback, core.BoxMeta{}, false
		if created, ok := exists[m.Name]; ok {
			actual = created
			if provider != "" && provider != actual {
				return nil, core.ErrActiveDifferentProvider.With("name", m.Name).
					With("active_provider", actual).With("requested_provider", provider)
			}
			data, err := stored.Machine(m.Name, actual)
			if err != nil {
				return nil, err //nolint:wrapcheck // already names the value
			}
			if meta, recorded, err = readBoxMeta(data); err != nil {
				return nil, err
			}
		}
		// The overrides of the provider may change the box settings.
		vm, err := vmConfig(loaded, actual, m.Name)
		if err != nil {
			return nil, err
		}
		query := store.Query{Name: vm.Box.V, Providers: s.inv.PluginTypes.BoxFormats(actual)}
		missing := fmt.Sprintf("The box '%s' is not installed for the provider '%s'.", vm.Box.V, actual)
		if recorded {
			query = store.Query{
				Name: meta.Name, Providers: []string{meta.Provider},
				Version: "= " + meta.Version, Architecture: meta.Architecture,
			}
			if query.Architecture == "" {
				query.Architecture = store.ArchNone
			}
			missing = fmt.Sprintf("The box '%s' (v%s) for the provider '%s' that this machine was made from "+
				"is not installed.", meta.Name, meta.Version, meta.Provider)
		}
		if query.Name == "" {
			ui.Output("This machine names no box.")
			continue
		}
		found, ok, err := s.store.Find(query)
		if err != nil {
			return nil, err //nolint:wrapcheck // already a message for the user
		}
		if !ok {
			ui.Output(missing)
			continue
		}
		if seen[found.Dir+vm.BoxVersion.V] {
			continue
		}
		seen[found.Dir+vm.BoxVersion.V] = true
		options := tls
		options.Insecure = options.Insecure || vm.BoxDownloadInsecure.V
		if options.CACert == "" {
			options.CACert = vm.BoxDownloadCACert.V
		}
		if options.CAPath == "" {
			options.CAPath = vm.BoxDownloadCAPath.V
		}
		if options.ClientCert == "" {
			options.ClientCert = vm.BoxDownloadClientCert.V
		}
		out = append(out, wantedBox{box: found, constraints: vm.BoxVersion.V, tls: options})
	}
	return out, nil
}

// vmConfig returns the "vm" settings of a machine as its provider sees them.
func vmConfig(loaded *load.Result, provider, machine string) (*config.VM, error) {
	env, err := loaded.Resolve(provider)
	if err != nil {
		return nil, err //nolint:wrapcheck // already a message for the user
	}
	for _, m := range env.Machines {
		if m.Name == machine {
			return &m.Config.VM, nil
		}
	}
	return nil, errMachine.With("name", machine)
}

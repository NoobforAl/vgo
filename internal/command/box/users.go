// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package box

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	store "github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/state"
)

const inUseQuery = "Box '%s' (v%s) with provider '%s' and\n" +
	"architectures '%s' appears to still be in use by\n" +
	"at least one Vagrant environment. Removing the box could corrupt\n" +
	"the environment. We recommend destroying these environments first:\n\n" +
	"%s\n\n" +
	"Are you sure you want to remove this box? [y/N] "

// removal says what to do with a box that a machine uses.
type removal struct {
	force bool // remove it without asking
	keep  bool // keep it without asking
}

// deleteUnused removes a box, unless a machine uses it and the user does not
// want it removed.
func (s *session) deleteUnused(ctx context.Context, b store.Box, r removal) error {
	if r.force && !r.keep {
		return s.delete(ctx, b)
	}
	users, err := s.users(b)
	if err != nil {
		return err
	}
	switch {
	case len(users) == 0:
		return s.delete(ctx, b)
	case r.keep:
		s.inv.UI.Info("Keeping box " + describe(b) + ", which is in use by: " + strings.Join(users, ", "))
		return nil
	}
	architecture := b.Architecture
	if architecture == "" {
		architecture = "n/a"
	}
	answer, err := project.Ask(ctx, s.inv.Interrupt, s.inv.UI,
		fmt.Sprintf(inUseQuery, b.Name, b.Version, b.Provider, architecture, strings.Join(users, "\n")))
	if err != nil {
		return err //nolint:wrapcheck // already a message for the user
	}
	if !strings.EqualFold(answer, "y") {
		return nil
	}
	return s.delete(ctx, b)
}

// users returns the machines that exist and were made from the box, as
// "name (ID: id)". They are found through the machine index of all projects.
func (s *session) users(b store.Box) ([]string, error) {
	entries, err := s.home.Index().List()
	if err != nil {
		return nil, err //nolint:wrapcheck // already a message for the user
	}
	var out []string
	for _, e := range entries {
		meta, found, err := recordedBox(s.inv.Platform, e)
		if err != nil {
			// What cannot be read may well use the box, so it counts.
			s.inv.UI.Warn(fmt.Sprintf("Warning: the box of the machine '%s' in %s cannot be read: %v",
				e.Name, e.ProjectDir, err))
		} else if !found || meta.Name != b.Name || meta.Version != b.Version ||
			meta.Provider != b.Provider || meta.Architecture != b.Architecture {
			continue
		}
		out = append(out, fmt.Sprintf("%s (ID: %s)", e.Name, e.ID))
	}
	return out, nil
}

// recordedBox reads which box the machine of an index entry was made from. The
// result is false for a machine that no longer exists or records no box.
func recordedBox(p platform.Platform, e state.Entry) (core.BoxMeta, bool, error) {
	// The entry says where that project keeps its state, whatever this one uses.
	lookup := p.LookupEnv
	p.LookupEnv = func(key string) (string, bool) {
		if key == "VGO_DOTFILE_PATH" {
			return e.DotfileDir, true
		}
		return lookup(key)
	}
	stored, err := state.NewProject(p, e.ProjectDir)
	if err != nil {
		return core.BoxMeta{}, false, err //nolint:wrapcheck // already describes the problem
	}
	data, err := stored.Machine(e.Name, e.Provider)
	if err != nil {
		return core.BoxMeta{}, false, err //nolint:wrapcheck // already names the value
	}
	if id, err := data.ID(); err != nil || id == "" {
		return core.BoxMeta{}, false, err //nolint:wrapcheck // already names the machine
	}
	return readBoxMeta(data)
}

// readBoxMeta reads the box recorded for a machine, if there is one.
func readBoxMeta(data *state.Machine) (core.BoxMeta, bool, error) {
	var meta core.BoxMeta
	raw, err := data.ReadFile(core.BoxMetaFile)
	if errors.Is(err, fs.ErrNotExist) {
		return meta, false, nil
	}
	if err != nil {
		return meta, false, err //nolint:wrapcheck // already names the machine
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return meta, false, fmt.Errorf("read %s of machine %q: %w", core.BoxMetaFile, data.Name(), err)
	}
	return meta, true, nil
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package globalstatus

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/state"
)

const kept = "Warning: could not check the machine %s (%s) in %s,\nso it was kept: %v"

// prune removes the entries that lead to no machine. An entry that cannot be
// checked is kept: a machine may still be behind it.
func prune(ctx context.Context, inv *cli.Invocation, registry core.Registry, index *state.Index) error {
	entries, err := index.List()
	if err != nil {
		return err //nolint:wrapcheck // already a message for the user
	}
	for _, e := range entries {
		ok, err := valid(ctx, inv, registry, e)
		if ctx.Err() != nil {
			return action.ErrInterrupted.Wrap(ctx.Err())
		}
		if err != nil {
			inv.UI.Warn(fmt.Sprintf(kept, e.ID[:shownID], e.Name, e.ProjectDir, err))
			continue
		}
		if ok {
			continue
		}
		if err := index.Delete(ctx, e.ID); err != nil {
			return fmt.Errorf("prune the machine %s: %w", e.ID[:shownID], err)
		}
	}
	return nil
}

// valid says whether an entry still leads to its machine: the project is there,
// it has data of the machine, still defines it, and the provider knows it.
func valid(ctx context.Context, inv *cli.Invocation, registry core.Registry, e state.Entry) (bool, error) {
	gone, err := project.Vanished(e.ProjectDir)
	if err != nil || gone {
		return false, err //nolint:wrapcheck // already a message for the user
	}
	// Looked at before the Vagrantfile, which may be broken by now.
	data, err := state.NewProject(project.EntryPlatform(inv.Platform, e), e.ProjectDir)
	if err != nil {
		return false, err //nolint:wrapcheck // already names the directory
	}
	active, err := data.Machines()
	if err != nil {
		return false, err //nolint:wrapcheck // already a message for the user
	}
	if !slices.Contains(active, state.MachineRef{Name: e.Name, Provider: e.Provider}) {
		return false, nil
	}
	p, err := project.OpenEntry(inv, registry, e)
	if err != nil {
		return false, err //nolint:wrapcheck // already a message for the user
	}
	m, err := p.Machine(ctx, e.Name, e.Provider)
	if errors.Is(err, core.ErrMachineNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err //nolint:wrapcheck // already a message for the user
	}
	// The directory holds another machine of that name now.
	if other := m.IndexID(); other != "" && other != e.ID {
		return false, nil
	}
	st, err := m.State(ctx)
	if err != nil {
		return false, err //nolint:wrapcheck // already names the machine
	}
	return st.ID != core.StateNotCreated, nil
}

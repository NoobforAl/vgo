// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

// TargetOptions says which machines a command is about.
type TargetOptions struct {
	Provider string // the provider asked for, if any
	// Autostart leaves out machines with autostart off when no name is given,
	// as "up" does. The result may then be empty.
	Autostart bool
	// Single is for commands that work on one machine: with several to choose
	// from, the primary one is used.
	Single bool
	// Reverse gives the order for teardown.
	Reverse bool
}

// Targets returns the machines the names stand for, or all of them without
// names. A name between slashes is a regular expression. A machine named more
// than once is returned once.
func (e *Environment) Targets(ctx context.Context, names []string, o TargetOptions) ([]*Machine, error) {
	selected, err := e.targetNames(names, o.Autostart)
	if err != nil {
		return nil, err
	}
	if o.Single && len(selected) != 1 {
		primary, ok := e.PrimaryName()
		if !ok {
			return nil, ErrMultiVMTargetRequired
		}
		selected = []string{primary}
	}

	machines := make([]*Machine, 0, len(selected))
	for _, name := range selected {
		m, err := e.Machine(ctx, name, o.Provider)
		if err != nil {
			return nil, err
		}
		machines = append(machines, m)
	}
	if o.Reverse {
		slices.Reverse(machines)
	}
	return machines, nil
}

func (e *Environment) targetNames(names []string, autostart bool) ([]string, error) {
	if len(names) == 0 {
		var all []string
		for _, m := range e.opts.Project.Env.Machines {
			if m.Autostart || !autostart {
				all = append(all, m.Name)
			}
		}
		return all, nil
	}

	var out []string
	add := func(name string) {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	for _, name := range names {
		if len(name) < 3 || !strings.HasPrefix(name, "/") || !strings.HasSuffix(name, "/") {
			if _, err := e.configured(name); err != nil {
				return nil, err
			}
			add(name)
			continue
		}
		pattern, err := regexp.Compile(name[1 : len(name)-1])
		if err != nil {
			return nil, ErrBadPattern.With("pattern", name).Wrap(err)
		}
		matched := false
		for _, candidate := range e.MachineNames() {
			if pattern.MatchString(candidate) {
				matched = true
				add(candidate)
			}
		}
		if !matched {
			return nil, ErrNoMatch
		}
	}
	return out, nil
}

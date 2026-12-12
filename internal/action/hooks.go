// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package action

import (
	"maps"
	"slices"
)

// Hooks adds steps to chains. The zero value is ready to use. Register every
// hook before the first Apply; after that Hooks is safe for concurrent use.
//
// Steps added at the same place run in the order they were registered. Hooks do
// not apply to steps that hooks added.
type Hooks struct {
	before, after map[string][]Step // by step ID
	first, last   map[Name][]Step   // by action name
}

// Before adds steps in front of every step with the given ID.
func (h *Hooks) Before(id string, steps ...Step) { h.before = add(h.before, id, steps) }

// After adds steps behind every step with the given ID.
func (h *Hooks) After(id string, steps ...Step) { h.after = add(h.after, id, steps) }

// Prepend adds steps at the start of the named action, where they wrap all of
// it.
func (h *Hooks) Prepend(name Name, steps ...Step) { h.first = add(h.first, name, steps) }

// Append adds steps at the end of the named action. They run only if every step
// before them calls next.
func (h *Hooks) Append(name Name, steps ...Step) { h.last = add(h.last, name, steps) }

func add[K comparable](m map[K][]Step, key K, steps []Step) map[K][]Step {
	if m == nil {
		m = make(map[K][]Step)
	}
	m[key] = append(m[key], steps...)
	return m
}

// Apply returns a new chain with the hooks for the action added, including
// inside branches, and leaves c as it was. It also returns, sorted, the step
// IDs that have a hook but are nowhere in c.
func (h *Hooks) Apply(name Name, c Chain) (Chain, []string) {
	found := make(map[string]bool)
	body := h.edit(c, found)
	out := slices.Concat(h.first[name], body, h.last[name])

	targets := slices.AppendSeq(slices.Collect(maps.Keys(h.before)), maps.Keys(h.after))
	slices.Sort(targets)
	missing := slices.DeleteFunc(slices.Compact(targets), func(id string) bool { return found[id] })
	return out, missing
}

// edit returns c with the step hooks added and marks the IDs it saw in found.
func (h *Hooks) edit(c Chain, found map[string]bool) Chain {
	out := make(Chain, 0, len(c))
	for _, s := range c {
		found[s.ID] = true
		out = append(out, h.before[s.ID]...)
		out = append(out, h.editBranch(s, found))
		out = append(out, h.after[s.ID]...)
	}
	return out
}

// editBranch applies the step hooks to the chains of a branch step.
func (h *Hooks) editBranch(s Step, found map[string]bool) Step {
	if len(h.before)+len(h.after) == 0 || s.New == nil {
		return s
	}
	b, ok := s.New().(*Branch)
	if !ok {
		return s
	}
	for _, c := range []Chain{b.Test, b.Then, b.Else} {
		h.edit(c, found)
	}

	original := s.New
	s.New = func() Middleware {
		m := original()
		b, ok := m.(*Branch)
		if !ok {
			return m
		}
		ignored := make(map[string]bool)
		return &Branch{
			Test: h.edit(b.Test, ignored),
			Cond: b.Cond,
			Then: h.edit(b.Then, ignored),
			Else: h.edit(b.Else, ignored),
		}
	}
	return s
}

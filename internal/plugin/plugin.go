// Package plugin is the list of what vgo can use: providers and hooks. It is
// filled by explicit calls, in order; nothing registers itself.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package plugin

import (
	"errors"
	"slices"
	"sync"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/core"
)

// Errors to compare with errors.Is.
var (
	ErrDuplicate = apperr.New("plugin_duplicate", "A %{kind} named '%{name}' is already registered.")
	ErrInvalid   = apperr.New("plugin_invalid", "The %{kind} '%{name}' cannot be registered: it lacks %{missing}.")
)

// Hook adds steps to actions.
type Hook struct {
	Name string
	// Add is called on every Hooks value the registry builds.
	Add func(h *action.Hooks)
}

// Registry holds providers and hooks. The zero value is empty and ready to use.
// It is safe for use by several goroutines.
type Registry struct {
	mu        sync.RWMutex
	providers []core.ProviderDescriptor
	hooks     []Hook
}

var _ core.Registry = (*Registry)(nil)

// RegisterProvider adds a provider.
func (r *Registry) RegisterProvider(d core.ProviderDescriptor) error {
	var missing error
	switch {
	case d.Name == "":
		missing = errors.New("a name")
	case d.Usable == nil:
		missing = errors.New("a Usable function")
	case d.New == nil:
		missing = errors.New("a New function")
	}
	if missing != nil {
		return ErrInvalid.With("kind", "provider").With("name", d.Name).With("missing", missing)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if slices.ContainsFunc(r.providers, func(o core.ProviderDescriptor) bool { return o.Name == d.Name }) {
		return ErrDuplicate.With("kind", "provider").With("name", d.Name)
	}
	d.BoxFormats = slices.Clone(d.BoxFormats)
	r.providers = append(r.providers, d)
	return nil
}

// RegisterHook adds a hook. Hooks apply in the order registered.
func (r *Registry) RegisterHook(h Hook) error {
	if h.Name == "" || h.Add == nil {
		return ErrInvalid.With("kind", "hook").With("name", h.Name).With("missing", "a name or an Add function")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if slices.ContainsFunc(r.hooks, func(o Hook) bool { return o.Name == h.Name }) {
		return ErrDuplicate.With("kind", "hook").With("name", h.Name)
	}
	r.hooks = append(r.hooks, h)
	return nil
}

// Provider returns the provider with the name.
func (r *Registry) Provider(name string) (core.ProviderDescriptor, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, d := range r.providers {
		if d.Name == name {
			return d, true
		}
	}
	return core.ProviderDescriptor{}, false
}

// Providers returns every provider in the order registered.
func (r *Registry) Providers() []core.ProviderDescriptor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.providers)
}

// Hooks returns the hooks registered so far.
func (r *Registry) Hooks() *action.Hooks {
	r.mu.RLock()
	hooks := slices.Clone(r.hooks)
	r.mu.RUnlock()
	out := &action.Hooks{}
	for _, h := range hooks {
		h.Add(out)
	}
	return out
}

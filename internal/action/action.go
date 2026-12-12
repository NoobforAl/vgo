// Package action runs the two-phase middleware chains behind every machine
// action. A step does its work before calling next, after it, or both; the
// work after next runs in reverse order. When a run fails or is interrupted,
// every step that was entered gets the chance to undo what it did.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package action

import (
	"context"
	"sync"

	"github.com/NoobforAl/vgo/internal/ui"
)

// Name is the name of an action, such as "up". Commands, hooks and triggers
// address actions by it.
type Name string

// Next runs the rest of the chain. A step that does not call it ends the chain.
type Next func(ctx context.Context) error

// Middleware is one step of an action.
//
// A step that gets an error from next normally returns it. One that handles the
// error and returns nil ends the failure, and nothing is recovered; an
// interrupt cannot be ended that way.
type Middleware interface {
	Call(ctx context.Context, r *Run, next Next) error
}

// Recoverer is a Middleware that can undo its work.
//
// Recover is called when the run fails or is interrupted, on every step that
// was entered, newest first, including steps that had already finished. The
// context is not cancelled. A Runner used inside Recover does not see the
// interrupt that stopped the outer run.
type Recoverer interface {
	Recover(ctx context.Context, r *Run, cause error)
}

// Step is an entry in a chain.
type Step struct {
	// ID is stable; hooks and triggers target it.
	ID string
	// New returns the middleware for one pass through the step. It must be free
	// of side effects, because Hooks also calls it to find branches.
	New func() Middleware
}

// Chain is a sequence of steps. A chain is not changed by running it, so one
// value can serve several runs at once.
type Chain []Step

// Run is the state shared by the steps of one action. It is safe for use by
// several goroutines and must not be copied.
type Run struct {
	Action Name
	UI     ui.UI

	mu     sync.RWMutex
	values map[any]any
}

// Key names a value of type T kept in a Run. Make keys with NewKey.
type Key[T any] struct{ id *byte }

// NewKey returns a key that differs from every other key.
func NewKey[T any]() Key[T] { return Key[T]{id: new(byte)} }

// Set stores v in r.
func (k Key[T]) Set(r *Run, v T) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = make(map[any]any)
	}
	r.values[k] = v
}

// Get returns the value stored in r and whether there is one.
func (k Key[T]) Get(r *Run) (T, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	raw, ok := r.values[k]
	// The assertion only fails for a nil interface value, which is the zero T.
	v, _ := raw.(T)
	return v, ok
}

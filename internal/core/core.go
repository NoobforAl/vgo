// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

// Package core holds the domain of vgo: environments, machines and what a
// provider has to do. It chooses providers, picks the machines a command is
// about and runs actions on them.
package core

import (
	"context"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
)

// Provider backs one machine. Its methods may be called from several goroutines.
type Provider interface {
	// Action returns the chain of the named action, or false if the provider
	// does not support it.
	Action(name action.Name) (action.Chain, bool)
	// State asks what the machine is doing. It changes nothing.
	State(ctx context.Context) (State, error)
	// SSHInfo returns how to reach the machine, or nil if it is not ready yet.
	SSHInfo(ctx context.Context) (*SSHInfo, error)
	// MachineIDChanged tells the provider that the ID of the machine changed.
	MachineIDChanged()
}

// StateID identifies the state of a machine. Providers define their own besides
// StateNotCreated.
type StateID string

// StateNotCreated is the state of a machine that does not exist. Every provider
// uses it: an action that ends in it removes what vgo keeps about the machine.
const StateNotCreated StateID = "not_created"

// State is what a provider says about a machine.
type State struct {
	ID    StateID
	Short string // a few words, such as "not created"; kept in the machine index
	Long  string // a sentence or more for "status"
}

// SSHInfo is how a provider says a machine is reached.
type SSHInfo struct {
	Host     string
	Port     int
	Username string
	// PrivateKeyPaths holds the keys to try, if the provider has any.
	PrivateKeyPaths []string
}

// ProviderDescriptor describes a provider before any machine uses it.
type ProviderDescriptor struct {
	Name     string
	Priority int // a higher one is preferred
	Parallel bool
	// BoxOptional says that a machine needs no box.
	BoxOptional bool
	// Costly says that asking Usable is not free: it starts the program of a
	// plugin. A machine that names the provider then gets it as its default
	// without asking, and learns why it cannot be used when it is.
	Costly bool
	// Defaultable says that the provider may be chosen for a machine that does
	// not configure it.
	Defaultable bool
	BoxFormats  []string
	// Usable returns why the provider cannot be used on this host, or nil.
	Usable func(ctx context.Context) error
	// New returns the provider of one machine. It writes nothing.
	New func(m MachineContext) (Provider, error)
	// PackageBase writes a box of a machine vgo did not make, known by its name
	// or ID, for "package --base". It changes nothing on that machine. Nil if
	// the provider cannot.
	PackageBase func(ctx context.Context, name string, req PackageRequest, u ui.UI) error
	// SnapshotNames returns the snapshots of the machine with the ID, for shell
	// completion: it only reads files and starts no program. Nil if the provider
	// cannot do that.
	SnapshotNames func(id string) []string
}

// MachineContext is what a provider knows about its machine.
type MachineContext interface {
	Name() string
	ProviderName() string
	// ID returns the provider's ID of the machine, or "" if it has none.
	ID() string
	Config() *config.Config
	UI() ui.UI
	// Data is the data directory of the machine.
	Data() *state.Machine
	ProjectDir() string
}

// Registry is where the providers and hooks come from. plugin.Registry
// implements it.
type Registry interface {
	Provider(name string) (ProviderDescriptor, bool)
	// Providers returns every provider in the order registered.
	Providers() []ProviderDescriptor
	// Hooks returns the hooks of all plugins, ready to apply.
	Hooks() *action.Hooks
}

// MachineKey is how the steps of an action reach the machine they act on.
var MachineKey = action.NewKey[*Machine]()

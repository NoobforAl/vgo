package pluginhost

import (
	"context"
	"fmt"
	"sync"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// Provisioners is where the plugin provisioners come from.
type Provisioners interface {
	// ProvisionerTypes lists the types that installed plugins provide.
	ProvisionerTypes() []string
	// Provisioner starts the plugin that has the type. log receives what the
	// plugin prints. The caller calls stop when it is done.
	Provisioner(ctx context.Context, kind string, log func(string)) (p sdk.Provisioner, stop func() error, err error)
}

// Folders is where the plugin synced folders come from.
type Folders interface {
	// FolderTypes lists the types that installed plugins provide.
	FolderTypes() []string
	// SyncedFolder starts the plugin that has the type, as Provisioner does.
	SyncedFolder(ctx context.Context, kind string, log func(string)) (f sdk.SyncedFolder, stop func() error, err error)
}

// Machine is the sdk.Machine of a machine of vgo. It connects when the plugin
// first needs the guest. Close it.
type Machine struct {
	MachineName  string
	ProviderName string
	// Say shows a line about the machine to the user.
	Say func(string)
	// Connect returns a communicator to the running machine.
	Connect func(ctx context.Context) (core.Communicator, error)
	// Borrowed says that the communicator belongs to someone else, who closes
	// it.
	Borrowed bool

	mu           sync.Mutex
	communicator core.Communicator
}

var _ sdk.Machine = (*Machine)(nil)

// Name returns the name of the machine.
func (m *Machine) Name() string { return m.MachineName }

// Provider returns the name of its provider.
func (m *Machine) Provider() string { return m.ProviderName }

// Output shows a line to the user.
func (m *Machine) Output(msg string) {
	if m.Say != nil {
		m.Say(msg)
	}
}

func (m *Machine) connected(ctx context.Context) (core.Communicator, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.communicator != nil {
		return m.communicator, nil
	}
	c, err := m.Connect(ctx)
	if err != nil {
		return nil, err
	}
	m.communicator = c
	return c, nil
}

// Execute runs a command in the guest.
func (m *Machine) Execute(ctx context.Context, g sdk.GuestCommand) (int, error) {
	c, err := m.connected(ctx)
	if err != nil {
		return 0, err
	}
	return c.Execute(ctx, core.GuestCommand{Line: g.Line, Sudo: g.Sudo, Stdout: g.Stdout, Stderr: g.Stderr}) //nolint:wrapcheck // the communicator says what failed
}

// Upload copies from the host into the guest.
func (m *Machine) Upload(ctx context.Context, from, to string) error {
	c, err := m.connected(ctx)
	if err != nil {
		return err
	}
	return c.Upload(ctx, from, to) //nolint:wrapcheck // the communicator says what failed
}

// Close ends the connection the Machine made.
func (m *Machine) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.communicator
	m.communicator = nil
	if c == nil || m.Borrowed {
		return nil
	}
	if err := c.Close(); err != nil {
		return fmt.Errorf("close the connection to machine %q: %w", m.MachineName, err)
	}
	return nil
}

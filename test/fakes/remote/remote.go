// Package remote pretends to be the inside of a machine: a communicator and a
// guest that record what they are asked. It is for tests only.
package remote

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"

	"github.com/NoobforAl/vgo/internal/core"
)

// Upload is one call of Upload. Content is what the file held then, and is nil
// for a directory.
type Upload struct {
	From, To string
	Content  []byte
}

// Reply is the answer to a command.
type Reply struct {
	Status         int
	Stdout, Stderr string
	Err            error
}

// Communicator records commands and uploads. The zero value answers every
// command with status 0 and no output. It is safe for use by several
// goroutines.
type Communicator struct {
	// Answer replies to a command. Nil replies with status 0.
	Answer func(c core.GuestCommand) Reply
	// NotReady makes Ready report false.
	NotReady bool
	// WaitErr is what WaitReady returns.
	WaitErr error
	// UploadErr is what Upload returns.
	UploadErr error

	mu      sync.Mutex
	events  []string
	uploads []Upload
}

var _ core.Communicator = (*Communicator)(nil)

// Note adds an entry to the events.
func (c *Communicator) Note(event string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, event)
}

// Events returns what happened, in order: "exec <line>", "sudo <line>",
// "upload <to>", "wait", "close" and what was noted.
func (c *Communicator) Events() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.events)
}

// Uploads returns the uploads made.
func (c *Communicator) Uploads() []Upload {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.uploads)
}

// Ready reports whether the machine answers.
func (c *Communicator) Ready(context.Context) (bool, error) { return !c.NotReady, nil }

// WaitReady records the wait.
func (c *Communicator) WaitReady(context.Context) error {
	c.Note("wait")
	return c.WaitErr
}

// Execute records the command and gives its reply.
func (c *Communicator) Execute(_ context.Context, command core.GuestCommand) (int, error) {
	if command.Sudo {
		c.Note("sudo " + command.Line)
	} else {
		c.Note("exec " + command.Line)
	}
	var reply Reply
	if c.Answer != nil {
		reply = c.Answer(command)
	}
	for _, out := range []struct {
		to   io.Writer
		text string
	}{{command.Stdout, reply.Stdout}, {command.Stderr, reply.Stderr}} {
		if out.to != nil && out.text != "" {
			if _, err := io.WriteString(out.to, out.text); err != nil {
				return -1, fmt.Errorf("write the output: %w", err)
			}
		}
	}
	return reply.Status, reply.Err
}

// Upload records the upload and what the file holds.
func (c *Communicator) Upload(_ context.Context, from, to string) error {
	u := Upload{From: from, To: to}
	info, err := os.Stat(from)
	if err != nil {
		return fmt.Errorf("look at the upload: %w", err)
	}
	if !info.IsDir() {
		if u.Content, err = os.ReadFile(from); err != nil {
			return fmt.Errorf("read the upload: %w", err)
		}
	}
	c.Note("upload " + to)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.uploads = append(c.uploads, u)
	return c.UploadErr
}

// Download does nothing.
func (c *Communicator) Download(context.Context, string, string) error { return nil }

// Close records that the connection was dropped.
func (c *Communicator) Close() error {
	c.Note("close")
	return nil
}

// BareGuest is a guest with no optional capability.
type BareGuest struct{}

var _ core.Guest = BareGuest{}

// Name returns "bare".
func (BareGuest) Name() string { return "bare" }

// Halt does nothing.
func (BareGuest) Halt(context.Context, core.Communicator) error { return nil }

// InsertPublicKey does nothing.
func (BareGuest) InsertPublicKey(context.Context, core.Communicator, string) error { return nil }

// RemovePublicKey does nothing.
func (BareGuest) RemovePublicKey(context.Context, core.Communicator, string) error { return nil }

// Guest mounts folders, prepares for rsync and reboots, and records each in the
// events of the communicator.
type Guest struct {
	BareGuest
	mu       sync.Mutex
	mounts   []core.SharedMount
	prepared []string
}

var (
	_ core.SharedFolderMounter = (*Guest)(nil)
	_ core.RsyncPreparer       = (*Guest)(nil)
	_ core.Rebooter            = (*Guest)(nil)
)

// Name returns "linux".
func (*Guest) Name() string { return "linux" }

func note(c core.Communicator, event string) {
	if fake, ok := c.(*Communicator); ok {
		fake.Note(event)
	}
}

// MountSharedFolder records the mount.
func (g *Guest) MountSharedFolder(_ context.Context, c core.Communicator, m core.SharedMount) error {
	note(c, "mount "+m.GuestPath)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.mounts = append(g.mounts, m)
	return nil
}

// Mounts returns the mounts made.
func (g *Guest) Mounts() []core.SharedMount {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.mounts)
}

// PrepareRsync records the path.
func (g *Guest) PrepareRsync(_ context.Context, c core.Communicator, guestPath string) error {
	note(c, "prepare-rsync "+guestPath)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.prepared = append(g.prepared, guestPath)
	return nil
}

// Prepared returns the paths prepared for rsync.
func (g *Guest) Prepared() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.prepared)
}

// Reboot records the restart.
func (g *Guest) Reboot(_ context.Context, c core.Communicator) error {
	note(c, "reboot")
	return nil
}

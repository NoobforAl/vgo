// Package hostcheck compares what the machines of a run need with what the
// computer has, and asks the user what to do when it is not enough (ADR-038).
// Disk space is checked by the providers (ADR-028).
package hostcheck

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/ui"
)

// minMemoryMB is the smallest size offered for a machine.
const minMemoryMB = 128

// attempts is how often a number that cannot be used is asked for again.
const attempts = 3

// ErrResources reports that a machine was not started for lack of memory or
// processors.
var ErrResources = apperr.New("host_resources",
	"The machine was not started: this computer does not have what it needs.\n"+
		"Close other programs, give the machine less, or pass --ignore-resource-check.")

// Size is what a machine takes of the computer while it runs. Zero means that
// it is not known.
type Size struct {
	CPUs     int
	MemoryMB int
}

// Options is what a Budget works with.
type Options struct {
	Platform platform.Platform
	// Ignore goes on whatever the computer has (--ignore-resource-check).
	Ignore bool
	// Interrupt ends the wait for an answer; nil never does.
	Interrupt <-chan struct{}
}

// Budget admits the machines of one run, one after the other. It is safe for use
// by several goroutines.
type Budget struct {
	o Options

	mu       sync.Mutex
	measured bool
	cpus     int
	// free is the memory new machines can have, in bytes, as it was before the
	// first one of this run; 0 if it cannot be told.
	free  uint64
	taken uint64 // what the machines admitted so far need
}

// New returns a Budget. It measures the computer when the first machine asks.
func New(o Options) *Budget { return &Budget{o: o} }

// Admit decides how a machine that is about to start is to be started. It
// returns need, or less if the user chose a smaller size; shrinkable says that
// the provider can still change the size. u is where the user is told and
// asked.
func (b *Budget) Admit(ctx context.Context, u ui.UI, need Size, shrinkable bool) (Size, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.measure(u)

	bytes := inBytes(need.MemoryMB)
	memoryShort := bytes > 0 && b.free > 0 && b.taken+bytes > b.free
	cpusShort := need.CPUs > 0 && b.cpus > 0 && need.CPUs > b.cpus
	if !memoryShort && !cpusShort {
		b.taken += bytes
		return need, nil
	}

	b.warn(u, need, memoryShort, cpusShort)
	switch {
	case b.o.Ignore:
		u.Warn("Continuing because of --ignore-resource-check.")
		b.taken += bytes
		return need, nil
	case !u.Interactive():
		u.Warn("Free some memory, give the machine less, or pass --ignore-resource-check to continue anyway.")
		return Size{}, ErrResources
	}

	cancel := "2"
	choices := "  1) Continue anyway\n  2) Cancel (default)"
	if shrinkable {
		cancel = "3"
		choices = "  1) Continue anyway\n  2) Use a smaller size\n  3) Cancel (default)"
	}
	u.Info(choices)
	answer, err := b.ask(ctx, u, "Choice ["+cancel+"]: ")
	if err != nil {
		return Size{}, err
	}
	switch {
	case answer == "1":
		b.taken += bytes
		return need, nil
	case answer == "2" && shrinkable:
		smaller, err := b.smaller(ctx, u, need)
		if err != nil {
			return Size{}, err
		}
		b.taken += inBytes(smaller.MemoryMB)
		return smaller, nil
	}
	return Size{}, ErrResources
}

// measure reads the computer once. What cannot be read is not checked, which is
// said.
func (b *Budget) measure(u ui.UI) {
	if b.measured {
		return
	}
	b.measured = true
	if b.o.Platform.CPUs != nil {
		b.cpus = b.o.Platform.CPUs()
	}
	if b.o.Platform.Memory == nil {
		return
	}
	available, total, err := b.o.Platform.Memory()
	if err != nil {
		u.Warn("Warning: the memory of this computer could not be checked: " + err.Error())
		return
	}
	b.free = available
	if available == 0 {
		b.free = total
	}
}

func (b *Budget) warn(u ui.UI, need Size, memoryShort, cpusShort bool) {
	lines := []string{"Warning: this computer may not have what this machine needs."}
	if memoryShort {
		others := ""
		if b.taken > 0 {
			others = fmt.Sprintf(" (and %s by the other machines of this run)", size(b.taken))
		}
		lines = append(lines, fmt.Sprintf("  Memory: %s needed%s, %s free.",
			size(inBytes(need.MemoryMB)), others, size(b.free)))
	}
	if cpusShort {
		lines = append(lines, fmt.Sprintf("  CPUs: %d needed, the computer has %d.", need.CPUs, b.cpus))
	}
	u.Warn(strings.Join(lines, "\n"))
}

// smaller asks for the size the user wants instead. Only what is known of the
// machine is asked about.
func (b *Budget) smaller(ctx context.Context, u ui.UI, need Size) (Size, error) {
	out := need
	var err error
	if need.MemoryMB > 0 {
		suggested := need.MemoryMB
		if b.free > 0 && b.taken+inBytes(need.MemoryMB) > b.free {
			// What is left, in steps of 128 MB.
			left := int((b.free - min(b.free, b.taken)) >> 20)
			suggested = min(need.MemoryMB, max(minMemoryMB, left/minMemoryMB*minMemoryMB))
		}
		out.MemoryMB, err = b.number(ctx, u, "Memory in MB", suggested, min(minMemoryMB, need.MemoryMB), need.MemoryMB)
		if err != nil {
			return Size{}, err
		}
	}
	if need.CPUs > 0 {
		suggested := need.CPUs
		if b.cpus > 0 {
			suggested = min(need.CPUs, b.cpus)
		}
		out.CPUs, err = b.number(ctx, u, "CPUs", suggested, 1, need.CPUs)
		if err != nil {
			return Size{}, err
		}
	}
	return out, nil
}

func (b *Budget) number(ctx context.Context, u ui.UI, what string, suggested, least, most int) (int, error) {
	for range attempts {
		answer, err := b.ask(ctx, u, fmt.Sprintf("%s [%d]: ", what, suggested))
		if err != nil {
			return 0, err
		}
		if answer == "" {
			return suggested, nil
		}
		if n, err := strconv.Atoi(answer); err == nil && n >= least && n <= most {
			return n, nil
		}
		u.Warn(fmt.Sprintf("Give a number from %d to %d.", least, most))
	}
	return 0, ErrResources
}

// ask asks a question. A command that stops safely is not ended by Ctrl-C, so
// the wait for the answer watches the interrupt itself.
func (b *Budget) ask(ctx context.Context, u ui.UI, question string) (string, error) {
	type reply struct {
		answer string
		err    error
	}
	answered := make(chan reply, 1)
	go func() {
		answer, err := u.Ask(question)
		answered <- reply{answer, err}
	}()
	select {
	case r := <-answered:
		if r.err != nil {
			return "", fmt.Errorf("ask about the size of the machine: %w", r.err)
		}
		return strings.TrimSpace(r.answer), nil
	case <-b.o.Interrupt:
		return "", action.ErrInterrupted
	case <-ctx.Done():
		return "", action.ErrInterrupted.Wrap(ctx.Err())
	}
}

// inBytes turns megabytes into bytes; less than none is none.
func inBytes(mb int) uint64 {
	return uint64(max(mb, 0)) << 20 // #nosec G115 -- not negative
}

func size(n uint64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%.0f MiB", float64(n)/(1<<20))
}

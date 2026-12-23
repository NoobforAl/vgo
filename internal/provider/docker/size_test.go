package docker

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
)

// The size is offered until the engine takes it, and again only when changed.
func TestFollowSize(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sizes := [][2]uint{{80, 24}, {80, 24}, {80, 24}, {100, 30}}
	looked := 0
	size := func() (uint, uint, bool) {
		at := sizes[min(looked, len(sizes)-1)]
		looked++
		return at[0], at[1], true
	}
	var offered [][2]uint
	followSize(ctx, core.Streams{Size: size}, func(_ context.Context, columns, rows uint) error {
		offered = append(offered, [2]uint{columns, rows})
		if len(offered) == 1 {
			return errors.New("the program has not started")
		}
		if columns == 100 {
			cancel()
		}
		return nil
	})
	if want := [][2]uint{{80, 24}, {80, 24}, {100, 30}}; !slices.Equal(offered, want) {
		t.Errorf("offered %v, want %v", offered, want)
	}
}

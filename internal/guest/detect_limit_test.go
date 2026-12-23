package guest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/core"
)

// frozen is a machine that takes a command and never answers.
type frozen struct{ core.Communicator }

func (frozen) Execute(ctx context.Context, _ core.GuestCommand) (int, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}

func TestDetectStopsWhenTheMachineHasFrozen(t *testing.T) {
	_, err := detectWithin(t.Context(), frozen{}, "", 20*time.Millisecond)
	if !errors.Is(err, ErrNoAnswer) {
		t.Errorf("err = %v, want ErrNoAnswer", err)
	}

	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = detectWithin(stopped, frozen{}, "", time.Minute)
	if errors.Is(err, ErrNoAnswer) || !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want the interruption itself", err)
	}
}

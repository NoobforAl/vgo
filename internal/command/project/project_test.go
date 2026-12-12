package project

import (
	"context"
	"errors"
	"testing"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

// silent is a UI whose user never answers.
type silent struct {
	*uitest.Recorder
	release chan struct{}
}

func (s silent) Ask(string) (string, error) {
	<-s.release
	return "y", nil
}

func TestAskEndsOnInterrupt(t *testing.T) {
	u := silent{&uitest.Recorder{}, make(chan struct{})}
	defer close(u.release)

	interrupt := make(chan struct{})
	close(interrupt)
	if _, err := Ask(context.Background(), interrupt, u, "?"); !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("interrupt: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Ask(ctx, nil, u, "?"); !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("cancel: %v", err)
	}
}

func TestNegatable(t *testing.T) {
	for _, tt := range []struct {
		args         []string
		given, value bool
	}{
		{nil, false, true},
		{[]string{"--x"}, true, true},
		{[]string{"--no-x"}, true, false},
		{[]string{"--x", "--no-x"}, true, false},
		{[]string{"--no-x=false"}, true, true},
	} {
		fs := pflag.NewFlagSet("t", pflag.ContinueOnError)
		c := Negatable(fs, "x", true, "usage")
		if err := fs.Parse(tt.args); err != nil {
			t.Fatal(err)
		}
		if c.Given != tt.given || c.Value != tt.value {
			t.Errorf("%v: %+v", tt.args, *c)
		}
	}
}

package provider

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

func TestProvider(t *testing.T) {
	h := harness.New(t, harness.Single)
	for _, args := range [][]string{nil, {"--usable"}, {"default"}} {
		h.OK(Command(h.Registry), args...)
		if got := h.UI.Text("output"); got != "fake" {
			t.Errorf("%v: got %q", args, got)
		}
		if got := h.UI.Text("machine"); !strings.Contains(got, "provider-name,fake") {
			t.Errorf("%v: records %q", args, got)
		}
	}
	if _, err := h.Run(Command(h.Registry), "--install"); !errors.Is(err, project.ErrFlagUnsupported) {
		t.Errorf("--install: %v", err)
	}
}

func TestTheProviderOfTheMachineWins(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(up.Command(h.Registry))
	h.Env["VAGRANT_DEFAULT_PROVIDER"] = "other"
	h.OK(Command(h.Registry))
	if got := h.UI.Text("output"); got != "fake" {
		t.Errorf("got %q", got)
	}
}

func TestUnusable(t *testing.T) {
	h := harness.New(t, harness.Single)
	desc := h.World.Descriptor("broken")
	desc.Usable = func(context.Context) error { return errors.New("not installed") }
	if err := h.Registry.RegisterProvider(desc); err != nil {
		t.Fatal(err)
	}
	h.Env["VAGRANT_DEFAULT_PROVIDER"] = "broken"
	if code, err := h.Run(Command(h.Registry), "--usable"); code != 1 || !errors.Is(err, core.ErrProviderNotUsable) {
		t.Errorf("exit %d, %v", code, err)
	}
}

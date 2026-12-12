package plugin_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/test/fakes"
)

func TestProviders(t *testing.T) {
	world := &fakes.World{}
	r := &plugin.Registry{}
	for _, name := range []string{"zeta", "alpha"} {
		if err := r.RegisterProvider(world.Descriptor(name)); err != nil {
			t.Fatal(err)
		}
	}
	again := world.Descriptor("zeta")
	again.Priority = 99
	if err := r.RegisterProvider(again); !errors.Is(err, plugin.ErrDuplicate) || !strings.Contains(err.Error(), "'zeta'") {
		t.Errorf("duplicate: %v", err)
	}
	for _, strip := range []func(*core.ProviderDescriptor){
		func(d *core.ProviderDescriptor) { d.Name = "" },
		func(d *core.ProviderDescriptor) { d.Usable = nil },
		func(d *core.ProviderDescriptor) { d.New = nil },
	} {
		d := world.Descriptor("incomplete")
		strip(&d)
		if err := r.RegisterProvider(d); !errors.Is(err, plugin.ErrInvalid) {
			t.Errorf("incomplete: %v", err)
		}
	}

	all := r.Providers()
	if len(all) != 2 || all[0].Name != "zeta" || all[1].Name != "alpha" {
		t.Errorf("providers %+v", all)
	}
	all[0].Name = "changed"
	if d, ok := r.Provider("zeta"); !ok || d.Priority != 5 {
		t.Errorf("zeta: %+v, %v", d, ok)
	}
	if _, ok := r.Provider("incomplete"); ok {
		t.Error("an incomplete provider was kept")
	}
}

func TestHooks(t *testing.T) {
	r := &plugin.Registry{}
	hook := func(name string) plugin.Hook {
		return plugin.Hook{Name: name, Add: func(h *action.Hooks) {
			h.Append("up", action.Step{ID: name, New: func() action.Middleware { return last{} }})
		}}
	}
	for _, name := range []string{"second", "first"} {
		if err := r.RegisterHook(hook(name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.RegisterHook(hook("first")); !errors.Is(err, plugin.ErrDuplicate) {
		t.Errorf("duplicate: %v", err)
	}
	for _, bad := range []plugin.Hook{{Name: "nothing"}, {Add: func(*action.Hooks) {}}} {
		if err := r.RegisterHook(bad); !errors.Is(err, plugin.ErrInvalid) {
			t.Errorf("incomplete: %v", err)
		}
	}

	var got []string
	for range 2 { // every call builds the same hooks
		chain, missing := r.Hooks().Apply("up", nil)
		if len(missing) != 0 {
			t.Errorf("missing %v", missing)
		}
		for _, s := range chain {
			got = append(got, s.ID)
		}
	}
	if strings.Join(got, " ") != "second first second first" {
		t.Errorf("steps %v", got)
	}
}

type last struct{}

func (last) Call(context.Context, *action.Run, action.Next) error { return nil }

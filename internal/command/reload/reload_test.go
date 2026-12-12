package reload

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/test/fakes"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

const message = `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.post_up_message = "see the wiki"
end
`

func TestReload(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want fakes.Told
	}{
		{nil, fakes.Told{}},
		{[]string{"-f"}, fakes.Told{ForceHalt: true}},
		{[]string{"--force", "--provision"}, fakes.Told{ForceHalt: true, ForceProvision: true}},
		{[]string{"--no-provision"}, fakes.Told{NoProvision: true}},
		{[]string{"--provision-with", "shell"}, fakes.Told{ForceProvision: true, ProvisionWith: "shell"}},
	} {
		h := harness.New(t, message)
		h.OK(up.Command(h.Registry))
		h.OK(Command(h.Registry), tt.args...)
		h.Expect("see the wiki")
		if got, _ := h.World.Told("default", "reload"); got != tt.want {
			t.Errorf("%v: told %+v", tt.args, got)
		}
		want := []string{fakes.StepReloadHalt, fakes.StepReloadBoot}
		if log := h.World.Log("default"); !slices.Equal(log[len(log)-2:], want) {
			t.Errorf("%v: ran %v", tt.args, log)
		}
		for id, state := range h.World.Machines() {
			if state != fakes.Running {
				t.Errorf("%s is %s", id, state)
			}
		}
	}
}

func TestReloadNotCreated(t *testing.T) {
	h := harness.New(t, message)
	h.OK(Command(h.Registry))
	h.Expect("VM not created. Moving on...")
	if strings.Contains(h.UI.Text(), "see the wiki") {
		t.Error("a machine that was not reloaded has no message")
	}
	if _, ran := h.World.Told("default", "reload"); ran {
		t.Error("the reload action ran")
	}
}

func TestReloadRefuses(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want error
	}{
		{[]string{"--provision-with", "nope"}, project.ErrProvisionerFlag},
		{[]string{"--provider", "fake"}, cli.ErrInvalidOptions},
	} {
		h := harness.New(t, harness.Single)
		h.OK(up.Command(h.Registry))
		if _, err := h.Run(Command(h.Registry), tt.args...); !errors.Is(err, tt.want) {
			t.Errorf("%v: error %v", tt.args, err)
		}
		if _, ran := h.World.Told("default", "reload"); ran {
			t.Errorf("%v: the machine was reloaded", tt.args)
		}
	}
}

package resume

import (
	"errors"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/command/suspend"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/test/fakes"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

func TestResume(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want fakes.Told
	}{
		{nil, fakes.Told{}},
		{[]string{"--provision"}, fakes.Told{ForceProvision: true}},
		{[]string{"--no-provision"}, fakes.Told{NoProvision: true}},
		{[]string{"--provision-with", "shell,file"}, fakes.Told{ForceProvision: true, ProvisionWith: "shell,file"}},
	} {
		h := harness.New(t, harness.Single)
		h.OK(up.Command(h.Registry))
		h.OK(suspend.Command(h.Registry))
		h.OK(Command(h.Registry), tt.args...)
		if got, _ := h.World.Told("default", "resume"); got != tt.want {
			t.Errorf("%v: told %+v", tt.args, got)
		}
		for id, state := range h.World.Machines() {
			if state != fakes.Running {
				t.Errorf("%s is %s", id, state)
			}
		}
	}
}

func TestResumeNotCreated(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(Command(h.Registry))
	h.Expect("VM not created. Moving on...")
	if _, ran := h.World.Told("default", "resume"); ran {
		t.Error("the resume action ran")
	}
}

func TestResumeUnknownProvisioner(t *testing.T) {
	h := harness.New(t, harness.Single)
	if _, err := h.Run(Command(h.Registry), "--provision-with", "nope"); !errors.Is(err, project.ErrProvisionerFlag) {
		t.Errorf("error %v", err)
	}
}

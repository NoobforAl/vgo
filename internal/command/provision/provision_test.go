package provision

import (
	"errors"
	"slices"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/test/fakes"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

const file = `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.define "web" do |m|
    m.vm.provision "only-web", type: "shell", inline: "true"
  end
  c.vm.define "db"
end
`

func TestProvision(t *testing.T) {
	h := harness.New(t, file)
	h.OK(up.Command(h.Registry))
	h.OK(Command(h.Registry))
	for _, name := range []string{"web", "db"} {
		if got, ran := h.World.Told(name, "provision"); !ran || got != (fakes.Told{ForceProvision: true}) {
			t.Errorf("%s: told %+v, ran %v", name, got, ran)
		}
	}
}

func TestProvisionWith(t *testing.T) {
	h := harness.New(t, file)
	h.OK(up.Command(h.Registry))
	// A name of one machine counts for the whole command, as in Vagrant.
	h.OK(Command(h.Registry), "--provision-with", "only-web,shell")
	want := fakes.Told{ForceProvision: true, ProvisionWith: "only-web,shell"}
	if got, _ := h.World.Told("db", "provision"); got != want {
		t.Errorf("told %+v", got)
	}

	before := len(h.World.Log("web"))
	if _, err := h.Run(Command(h.Registry), "--provision-with", "nothing"); !errors.Is(err, project.ErrProvisionerFlag) {
		t.Errorf("an unknown name: %v", err)
	}
	if _, err := h.Run(Command(h.Registry), "db", "--provision-with", "only-web"); !errors.Is(err, project.ErrProvisionerFlag) {
		t.Errorf("a name of another machine: %v", err)
	}
	if got := h.World.Log("web"); len(got) != before {
		t.Errorf("steps ran: %v", got[before:])
	}
}

func TestProvisionOneMachine(t *testing.T) {
	h := harness.New(t, file)
	h.OK(up.Command(h.Registry))
	h.OK(Command(h.Registry), "db")
	if slices.Contains(h.World.Log("web"), fakes.StepProvision) {
		t.Errorf("web was provisioned: %v", h.World.Log("web"))
	}
	if !slices.Contains(h.World.Log("db"), fakes.StepProvision) {
		t.Errorf("db was not provisioned: %v", h.World.Log("db"))
	}
}

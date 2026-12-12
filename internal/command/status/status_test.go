package status

import (
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

func TestOneMachine(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(Command(h.Registry))
	want := "Current machine states:\n\ndefault                   not created (fake)\n\n" +
		"The fake machine is not created."
	if got := h.UI.Text("info"); got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
	h.OK(up.Command(h.Registry))
	h.OK(Command(h.Registry))
	h.Expect("default                   running (fake)", "The fake machine is running.")

	records := h.UI.Text("machine")
	for _, part := range []string{
		"provider-name,fake", "state,running", "state-human-short,running",
		"state-human-long,The fake machine is running.",
	} {
		if !strings.Contains(records, part) {
			t.Errorf("no record %q in:\n%s", part, records)
		}
	}
}

func TestSeveralMachines(t *testing.T) {
	long := "a-machine-with-a-name-longer-than-most"
	h := harness.New(t, `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.define "web"
  c.vm.define "`+long+`"
end
`)
	h.OK(up.Command(h.Registry), "web")
	h.OK(Command(h.Registry))
	h.Expect("web"+strings.Repeat(" ", len(long)-3)+" running (fake)\n"+long+" not created (fake)",
		"This environment represents multiple VMs.", "run `vgo status NAME`.")

	h.OK(Command(h.Registry), "web")
	h.Expect("The fake machine is running.")
}

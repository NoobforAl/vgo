package up

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/hostcheck"
	"github.com/NoobforAl/vgo/test/fakes"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

func states(h *harness.Harness) []core.StateID {
	return slices.Sorted(maps.Values(h.World.Machines()))
}

func TestUpCreatesAndStarts(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(Command(h.Registry))
	h.Expect("Bringing machine 'default' up with 'fake' provider...")
	if got := states(h); !slices.Equal(got, []core.StateID{fakes.Running}) {
		t.Errorf("machines: %v", got)
	}
	if got, ran := h.World.Told("default", "up"); !ran || got != (fakes.Told{}) {
		t.Errorf("a plain up told the steps %+v, ran %v", got, ran)
	}
}

func TestFlagsReachTheSteps(t *testing.T) {
	h := harness.New(t, harness.Single)
	h.OK(Command(h.Registry), "--no-provision", "--no-destroy-on-error", "--ignore-disk-space",
		"--no-install-provider", "--no-parallel")
	want := fakes.Told{NoProvision: true, KeepOnError: true, IgnoreDiskSpace: true}
	if got, _ := h.World.Told("default", "up"); got != want {
		t.Errorf("told %+v, want %+v", got, want)
	}
}

func TestResourceCheck(t *testing.T) {
	for _, tt := range []struct {
		name    string
		args    []string
		answers []string
		noTTY   bool
		made    bool
	}{
		{name: "no terminal", noTTY: true},
		{name: "cancel", answers: []string{""}},
		{name: "continue", answers: []string{"1"}, made: true},
		{name: "flag", args: []string{"--ignore-resource-check"}, noTTY: true, made: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := harness.New(t, harness.Single)
			h.CPUs, h.World.Needs = 2, hostcheck.Size{CPUs: 8}
			h.Answers, h.NoTTY = tt.answers, tt.noTTY
			_, err := h.Run(Command(h.Registry), tt.args...)
			if tt.made != (err == nil) || (!tt.made && !errors.Is(err, hostcheck.ErrResources)) {
				t.Fatalf("up = %v", err)
			}
			if got := len(h.World.Machines()); (got == 1) != tt.made {
				t.Errorf("%d machines", got)
			}
			h.Expect("CPUs: 8 needed, the computer has 2.")
		})
	}
}

func TestDestroyOnError(t *testing.T) {
	broken := errors.New("broken")
	for _, tt := range []struct {
		args []string
		kept int
	}{
		{nil, 0},
		{[]string{"--destroy-on-error"}, 0},
		{[]string{"--no-destroy-on-error"}, 1},
		{[]string{"--destroy-on-error=false"}, 1},
	} {
		h := harness.New(t, harness.Single)
		h.World.Inject("", fakes.StepReady, fakes.Fault{Err: broken})
		if code, err := h.Run(Command(h.Registry), tt.args...); code != 1 || !errors.Is(err, broken) {
			t.Fatalf("%v: %d %v", tt.args, code, err)
		}
		if got := len(h.World.Machines()); got != tt.kept {
			t.Errorf("%v: %d machines are left, want %d", tt.args, got, tt.kept)
		}
	}
}

func TestFlagsOfMissingFeaturesAreRefused(t *testing.T) {
	h := harness.New(t, harness.Single)
	if _, err := h.Run(Command(h.Registry), "--install-provider"); !errors.Is(err, project.ErrFlagUnsupported) {
		t.Errorf("--install-provider: %v", err)
	}
	if len(h.World.Machines()) != 0 {
		t.Error("a machine was made")
	}
}

// As in Vagrant, the last of the provisioning flags decides.
func TestProvisionFlags(t *testing.T) {
	file := `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.provision "setup", type: "shell", inline: "true"
  c.vm.provision "shell", name: "extra", inline: "true"
end
`
	for _, tt := range []struct {
		args []string
		want fakes.Told
	}{
		{nil, fakes.Told{}},
		{[]string{"--provision"}, fakes.Told{ForceProvision: true}},
		{[]string{"--provision-with", "setup,extra"}, fakes.Told{ForceProvision: true, ProvisionWith: "setup,extra"}},
		{[]string{"--provision-with=shell"}, fakes.Told{ForceProvision: true, ProvisionWith: "shell"}},
		{[]string{"--provision-with", "setup", "--no-provision"}, fakes.Told{NoProvision: true}},
		{[]string{"--no-provision", "--provision-with", "setup"}, fakes.Told{ForceProvision: true, ProvisionWith: "setup"}},
	} {
		h := harness.New(t, file)
		h.OK(Command(h.Registry), tt.args...)
		if got, _ := h.World.Told("default", "up"); got != tt.want {
			t.Errorf("%v: told %+v, want %+v", tt.args, got, tt.want)
		}
	}
	for args, want := range map[string]error{
		"--provision-with=":          cli.ErrInvalidOptions,
		"--provision-with=setup,nil": project.ErrProvisionerFlag,
	} {
		h := harness.New(t, file)
		if _, err := h.Run(Command(h.Registry), args); !errors.Is(err, want) {
			t.Errorf("%s: %v", args, err)
		}
		if len(h.World.Machines()) != 0 {
			t.Errorf("%s: a machine was made", args)
		}
	}
}

func TestUnknownFlagAndHelp(t *testing.T) {
	h := harness.New(t, harness.Single)
	if _, err := h.Run(Command(h.Registry), "--nonsense"); !errors.Is(err, cli.ErrInvalidOptions) {
		t.Errorf("unknown flag: %v", err)
	}
	h.OK(Command(h.Registry), "--help")
	h.Expect("--provider", "--no-destroy-on-error turns it off", "--ignore-disk-space")
}

func TestTargeting(t *testing.T) {
	h := harness.New(t, harness.Multi)
	h.OK(Command(h.Registry))
	h.Expect("'web1'", "'db'")
	if len(h.World.Machines()) != 2 || len(h.World.Log("web2")) != 0 {
		t.Errorf("a machine without autostart was brought up: %v", h.World.Log("web2"))
	}
	h.OK(Command(h.Registry), "web2")
	if len(h.World.Machines()) != 3 {
		t.Errorf("machines: %v", h.World.Machines())
	}
	if _, err := h.Run(Command(h.Registry), "nope"); !errors.Is(err, core.ErrMachineNotFound) {
		t.Errorf("unknown name: %v", err)
	}
	if _, err := h.Run(Command(h.Registry), "--provider", "absent"); !errors.Is(err, core.ErrActiveDifferentProvider) {
		t.Errorf("another provider for a machine that exists: %v", err)
	}
}

func TestNoMachinesToBringUp(t *testing.T) {
	h := harness.New(t, `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.define "web", autostart: false
end
`)
	h.OK(Command(h.Registry))
	h.Expect("No machines to bring up.")
	if len(h.World.Machines()) != 0 {
		t.Error("a machine was made")
	}
}

func TestPostUpMessage(t *testing.T) {
	h := harness.New(t, `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.post_up_message = "open localhost"
end
`)
	h.OK(Command(h.Registry))
	h.Expect("Machine 'default' has a post `vgo up` message.", "open localhost")
}

func TestInvalidConfigurationMakesNothing(t *testing.T) {
	h := harness.New(t, `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.define "good"
  c.vm.define "bad" do |m|
    m.vm.hostname = "not a name"
  end
end
`)
	if _, err := h.Run(Command(h.Registry)); !errors.Is(err, load.ErrInvalidConfig) {
		t.Fatalf("got %v", err)
	}
	if len(h.World.Machines()) != 0 {
		t.Error("a machine was made before the configuration was checked")
	}
	// Only the machines asked for are checked.
	h.OK(Command(h.Registry), "good")
}

func TestParallel(t *testing.T) {
	broken := errors.New("broken")
	for _, tt := range []struct {
		args []string
		made int
	}{
		{[]string{"--provider", "par"}, 1},                  // the other one is finished
		{[]string{"--provider", "par", "--no-parallel"}, 0}, // the first failure ends it
	} {
		h := harness.New(t, harness.Multi)
		desc := h.World.Descriptor("par")
		desc.Parallel = true
		if err := h.Registry.RegisterProvider(desc); err != nil {
			t.Fatal(err)
		}
		h.World.Inject("web1", fakes.StepReady, fakes.Fault{Err: broken})
		_, err := h.Run(Command(h.Registry), tt.args...)
		if !errors.Is(err, broken) || errors.Is(err, core.ErrBatch) != (tt.made == 1) {
			t.Errorf("%v: %v", tt.args, err)
		}
		if got := len(h.World.Machines()); got != tt.made {
			t.Errorf("%v: %d machines, want %d", tt.args, got, tt.made)
		}
	}
}

func TestInterrupt(t *testing.T) {
	h := harness.New(t, harness.Single)
	close(h.Interrupt)
	if _, err := h.Run(Command(h.Registry)); !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("got %v", err)
	}
	if len(h.World.Machines()) != 0 {
		t.Error("a machine was made")
	}
}

func TestNoProject(t *testing.T) {
	h := harness.New(t, "")
	if _, err := h.Run(Command(h.Registry)); !errors.Is(err, load.ErrNoEnvironment) {
		t.Errorf("got %v", err)
	}
}

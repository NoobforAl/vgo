package virtualbox

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/hostcheck"
)

// budget checks the host of the harness, as "up" does.
func (h *harness) budget(ignore bool) func(*action.Run) {
	b := hostcheck.New(hostcheck.Options{Platform: h.platform(), Ignore: ignore})
	return func(r *action.Run) { core.ResourcesKey.Set(r, b) }
}

// addSizedBox installs "test/box" with a machine of 2 processors and 2048 MB.
func (h *harness) addSizedBox() {
	h.t.Helper()
	sized := strings.Replace(testOVF, "</Envelope>", `<VirtualSystem><VirtualHardwareSection>
<Item><ResourceType>3</ResourceType><VirtualQuantity>2</VirtualQuantity></Item>
<Item><ResourceType>4</ResourceType><VirtualQuantity>2048</VirtualQuantity></Item>
</VirtualHardwareSection></VirtualSystem></Envelope>`, 1)
	if _, err := h.home.Ensure("tmp"); err != nil {
		h.t.Fatal(err)
	}
	_, err := h.boxes.Add(h.t.Context(), box.AddRequest{
		Sources: []string{h.boxFile("", sized)}, Name: "test/box", Providers: []string{Name},
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

func TestUpChecksTheMemory(t *testing.T) {
	bigger := configured(`config.vm.provider "virtualbox" do |v|
  v.memory = 4096
end`)
	for _, tt := range []struct {
		name    string
		project string
		hostMB  uint64
		answers []string
		ignore  bool
		creates bool
		needed  string // in the warning; empty for no warning
		memory  string // of the machine that was made
	}{
		{name: "enough", project: project, hostMB: 4096, creates: true},
		{name: "the box needs more", project: project, hostMB: 1024, answers: []string{""}, needed: "2.0 GiB needed, 1.0 GiB free"},
		{name: "the project needs more", project: bigger, hostMB: 3072, answers: []string{""}, needed: "4.0 GiB needed, 3.0 GiB free"},
		{name: "continue", project: bigger, hostMB: 3072, answers: []string{"1"}, creates: true, needed: "4.0 GiB needed", memory: "4096"},
		{name: "ignored", project: bigger, hostMB: 3072, ignore: true, creates: true, needed: "4.0 GiB needed", memory: "4096"},
		{name: "smaller", project: bigger, hostMB: 3072, answers: []string{"2", "1024", ""}, creates: true, needed: "4.0 GiB needed", memory: "1024"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, tt.project)
			h.addSizedBox()
			h.hostMB, h.ui.Answers = tt.hostMB, tt.answers
			_, err := h.run("up", h.budget(tt.ignore))
			if tt.creates != (err == nil) {
				t.Fatalf("up = %v\n%s", err, h.ui.Text())
			}
			// A refusal comes before anything is made.
			if !tt.creates && (!errors.Is(err, hostcheck.ErrResources) || len(h.vbox.changes()) != 0) {
				t.Errorf("up = %v, ran %q", err, h.vbox.changes())
			}
			warned := h.ui.Text("warn")
			if tt.needed == "" && strings.Contains(warned, "may not have") {
				t.Errorf("warned: %s", warned)
			}
			if !strings.Contains(warned, tt.needed) {
				t.Errorf("warned: %s", warned)
			}
			if tt.creates && h.only().memory != tt.memory {
				t.Errorf("the machine has %q MB, want %q", h.only().memory, tt.memory)
			}
			// The smaller size is set after the project's own, and before the start.
			if tt.name == "smaller" {
				ran := h.vbox.changes()
				own := slices.IndexFunc(ran, func(l string) bool { return strings.Contains(l, "--memory 4096") })
				small := slices.IndexFunc(ran, func(l string) bool { return strings.Contains(l, "--memory 1024") })
				start := index(t, ran, "startvm ")
				if own < 0 || small < own || start < small {
					t.Errorf("ran %q", ran)
				}
			}
		})
	}
}

// A machine that exists takes what VirtualBox says it has.
func TestUpChecksAnExistingMachine(t *testing.T) {
	for _, tt := range []struct {
		state   string
		answers []string
		err     error
		asked   string // a choice that is offered; empty for no question
	}{
		{state: "poweroff", answers: []string{""}, err: hostcheck.ErrResources, asked: "smaller size"},
		// A saved machine goes on with the memory it was saved with.
		{state: "saved", answers: []string{""}, err: hostcheck.ErrResources, asked: "Cancel"},
		{state: "saved", answers: []string{"1"}, asked: "Cancel"},
		// These have their memory already.
		{state: "running"},
		{state: "paused"},
	} {
		t.Run(tt.state+strings.Join(tt.answers, ""), func(t *testing.T) {
			h := newHarness(t, project)
			h.addBox()
			id := h.up().ID()
			for _, vm := range h.vbox.vms {
				vm.memory, vm.cpus = "8192", "2"
			}
			h.vbox.setState(id, tt.state)
			before := len(h.vbox.changes())
			h.hostMB, h.ui.Answers = 4096, tt.answers
			said := len(h.ui.Messages())
			_, err := h.run("up", h.budget(false))
			if !errors.Is(err, tt.err) {
				t.Fatalf("up = %v\n%s", err, h.ui.Text())
			}
			if tt.err != nil && len(h.vbox.changes()) != before {
				t.Errorf("ran %q", h.vbox.changes()[before:])
			}
			var offered []string
			for _, m := range h.ui.Messages()[said:] {
				if m.Kind == "info" && strings.Contains(m.Text, "1)") {
					offered = append(offered, m.Text)
				}
			}
			switch {
			case tt.asked == "" && len(offered) != 0:
				t.Errorf("asked: %q", offered)
			case tt.asked != "" && (len(offered) != 1 || !strings.Contains(offered[0], tt.asked)):
				t.Errorf("offered: %q", offered)
			case tt.state == "saved" && strings.Contains(offered[0], "smaller"):
				t.Errorf("offered: %q", offered)
			}
		})
	}
}

// Without a budget, as for "reload", nothing is checked.
func TestNoCheckWithoutABudget(t *testing.T) {
	h := newHarness(t, project)
	h.addSizedBox()
	h.hostMB = 1
	h.up()
}

func TestConfiguredSize(t *testing.T) {
	command := func(event string, words ...string) config.Customization {
		c := config.Customization{Event: event}
		for _, w := range words {
			c.Command = append(c.Command, config.Argument{Text: w})
		}
		return c
	}
	v := &config.VirtualBox{Customizations: []config.Customization{
		command("pre-import", "modifyvm", "x", "--memory", "512"),
		command("pre-boot", "modifyvm", "x", "--memory=1024", "--cpus", "3"),
		command("post-boot", "modifyvm", "x", "--cpus", "9"),
		command("pre-boot", "storageattach", "x", "--memory", "1"),
		command("pre-boot", "modifyvm", "x", "--cpus", "none", "--memory"),
	}}
	got := configuredSize(hostcheck.Size{CPUs: 1, MemoryMB: 256}, v)
	if got != (hostcheck.Size{CPUs: 3, MemoryMB: 1024}) {
		t.Errorf("got %+v", got)
	}
	own := hostcheck.Size{CPUs: 1, MemoryMB: 256}
	if got := configuredSize(own, nil); got != own {
		t.Errorf("got %+v", got)
	}
}

package external

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

// faults are the calls that go wrong, and what comes before them.
var faults = []struct {
	call   string
	before []action.Name
	action action.Name
	want   core.StateID // once the plugin works again
}{
	{"check", nil, "up", core.StateNotCreated},
	{"create", nil, "up", core.StateNotCreated},
	{"start", nil, "up", core.StateNotCreated},
	{"ssh", nil, "up", running},
	{"halt", []action.Name{"up"}, "halt", running},
	{"destroy", []action.Name{"up"}, "destroy", running},
	{"suspend", []action.Name{"up"}, "suspend", running},
	{"resume", []action.Name{"up", "suspend"}, "resume", suspended},
	{"state", []action.Name{"up"}, "halt", running},
}

// Whatever call a plugin breaks in, vgo says so, lets go of the machine, and
// knows afterwards what there is.
func TestFaults(t *testing.T) {
	for _, tt := range faults {
		for _, kind := range []string{"crash", "late", "fail", "hang"} {
			t.Run(tt.call+" "+kind, func(t *testing.T) {
				h := newHarness(t, "full", "")
				for _, name := range tt.before {
					h.do(name)
				}
				h.world.fault(t, tt.call, kind)
				if kind == "hang" {
					h.ask, h.work = 2*time.Second, 2*time.Second
				}
				err := h.run(tt.action)
				if !errors.Is(err, ErrPlugin) || !strings.Contains(err.Error(), "'tester'") {
					t.Errorf("got %v", err)
				}
				h.world.fault(t, tt.call, "")
				h.ask, h.work = 30*time.Second, 30*time.Second

				want := tt.want
				if kind == "late" {
					// The work was done before the plugin went.
					switch tt.call {
					case "halt":
						want = stopped
					case "destroy":
						want = core.StateNotCreated
					case "suspend":
						want = suspended
					case "resume":
						want = running
					}
				}
				if want == core.StateNotCreated {
					h.nothingLeft()
				} else if st, id := h.state(); st != want || id != "m1" {
					t.Errorf("state %q, want %q; ID %q", st, want, id)
				}
				// The lock is free, and the machine can be used and removed.
				h.do("up")
				h.do("destroy")
				h.nothingLeft()
			})
		}
	}
}

// A machine that Create began and gave up is destroyed.
func TestHalfMadeMachineIsRemoved(t *testing.T) {
	h := newHarness(t, "full", "")
	if err := os.WriteFile(filepath.Join(h.world.dir, "create-half"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.run("up"); !errors.Is(err, ErrPlugin) || !strings.Contains(err.Error(), "the disk is full") {
		t.Errorf("got %v", err)
	}
	h.wantCalls("started", "usable", "check", "create", "destroy")
	h.nothingLeft()
}

// If the clean-up fails too, vgo keeps the ID so that "destroy" can finish.
func TestFailedCleanUpKeepsTheID(t *testing.T) {
	h := newHarness(t, "full", "")
	h.world.fault(t, "start", "fail")
	h.world.fault(t, "destroy", "fail")
	if err := h.run("up"); !errors.Is(err, ErrPlugin) {
		t.Errorf("got %v", err)
	}
	if st, id := h.state(); st != stopped || id != "m1" {
		t.Errorf("state %q, ID %q", st, id)
	}
	h.world.fault(t, "destroy", "")
	h.do("destroy")
	h.nothingLeft()
}

func TestKeepOnError(t *testing.T) {
	h := newHarness(t, "full", "")
	h.world.fault(t, "start", "fail")
	if err := h.run("up", func(r *action.Run) { core.KeepOnErrorKey.Set(r, true) }); !errors.Is(err, ErrPlugin) {
		t.Errorf("got %v", err)
	}
	if st, _ := h.state(); st != stopped {
		t.Errorf("state %q", st)
	}
}

// Work may take longer than the limit while the plugin says something.
func TestLongWork(t *testing.T) {
	h := newHarness(t, "full", "")
	h.work = 2 * time.Second
	h.world.fault(t, "create", "chatty")
	h.do("up")
}

// An interrupt ends the call, and a machine that was being made is removed.
func TestInterrupt(t *testing.T) {
	for _, tt := range []struct{ call, kind, sign string }{
		{"create", "wait", "waiting"}, {"create", "hang", "hanging"}, {"start", "wait", "waiting"}, {"start", "hang", "hanging"},
	} {
		t.Run(tt.call+" "+tt.kind, func(t *testing.T) {
			h := newHarness(t, "full", "")
			h.world.fault(t, tt.call, tt.kind)
			h.interrupt = make(chan struct{})
			go func() {
				for range 3000 {
					if slices.Contains(h.world.journal(t), tt.sign) {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				close(h.interrupt)
			}()
			begin := time.Now()
			if err := h.run("up"); !errors.Is(err, action.ErrInterrupted) {
				t.Errorf("got %v", err)
			}
			if took := time.Since(begin); took > 25*time.Second {
				t.Errorf("the interrupt took %s", took)
			}
			h.interrupt = nil
			h.nothingLeft()
			h.world.fault(t, tt.call, "")
			h.do("up")
		})
	}
}

func TestUnusable(t *testing.T) {
	for _, kind := range []string{"fail", "crash"} {
		t.Run(kind, func(t *testing.T) {
			h := newHarness(t, "full", "")
			h.world.fault(t, "usable", kind)
			providers := New(Options{Start: startPlugin(h.world)})
			defer providers.Close()
			if err := providers.Descriptor(kinds[0]).Usable(t.Context()); !errors.Is(err, ErrPlugin) {
				t.Errorf("got %v", err)
			}
		})
	}
}

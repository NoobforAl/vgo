package hostcheck

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/ui"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

// host has 4 processors and the free memory in MB.
func host(freeMB uint64) platform.Platform {
	return platform.Platform{
		CPUs:   func() int { return 4 },
		Memory: func() (uint64, uint64, error) { return freeMB << 20, 16 << 30, nil },
	}
}

type silent struct{ *uitest.Recorder }

func (silent) Interactive() bool { return false }

func asked(r *uitest.Recorder) []string {
	var out []string
	for _, m := range r.Messages() {
		if m.Kind == "ask" {
			out = append(out, m.Text)
		}
	}
	return out
}

func TestFits(t *testing.T) {
	b := New(Options{Platform: host(4096)})
	r := &uitest.Recorder{}
	need := Size{CPUs: 4, MemoryMB: 2048}
	// Two machines that fit together get no question and no warning.
	for range 2 {
		got, err := b.Admit(t.Context(), r, need, true)
		if err != nil || got != need {
			t.Fatalf("%+v, %v", got, err)
		}
	}
	if r.Text() != "" {
		t.Errorf("said %q", r.Text())
	}
}

func TestChoices(t *testing.T) {
	need := Size{CPUs: 8, MemoryMB: 4096}
	for name, c := range map[string]struct {
		answers    []string
		shrinkable bool
		want       Size
		refused    bool
		asks       int
	}{
		"continue":                 {answers: []string{"1"}, shrinkable: true, want: need, asks: 1},
		"cancel is the default":    {answers: []string{""}, shrinkable: true, refused: true, asks: 1},
		"cancel":                   {answers: []string{"3"}, shrinkable: true, refused: true, asks: 1},
		"suggested smaller size":   {answers: []string{"2", "", ""}, shrinkable: true, want: Size{CPUs: 4, MemoryMB: 3072}, asks: 3},
		"typed smaller size":       {answers: []string{"2", "512", "1"}, shrinkable: true, want: Size{CPUs: 1, MemoryMB: 512}, asks: 3},
		"a bad number is repeated": {answers: []string{"2", "lots", "9999", "256", "2"}, shrinkable: true, want: Size{CPUs: 2, MemoryMB: 256}, asks: 5},
		"three bad numbers cancel": {answers: []string{"2", "a", "b", "c"}, shrinkable: true, refused: true, asks: 4},
		"no smaller size":          {answers: []string{"2"}, refused: true, asks: 1},
	} {
		t.Run(name, func(t *testing.T) {
			b := New(Options{Platform: host(3100)})
			r := &uitest.Recorder{Answers: c.answers}
			got, err := b.Admit(t.Context(), r, need, c.shrinkable)
			switch {
			case c.refused && !errors.Is(err, ErrResources):
				t.Fatalf("got %+v, %v", got, err)
			case !c.refused && (err != nil || got != c.want):
				t.Fatalf("got %+v, %v; want %+v", got, err, c.want)
			}
			if q := asked(r); len(q) != c.asks {
				t.Errorf("asked %q", q)
			}
			warned := r.Text("warn")
			for _, part := range []string{"Memory: 4.0 GiB needed, 3.0 GiB free.", "CPUs: 8 needed, the computer has 4."} {
				if !strings.Contains(warned, part) {
					t.Errorf("warned %q", warned)
				}
			}
			if shrinks := strings.Contains(r.Text("info"), "smaller"); shrinks != c.shrinkable {
				t.Errorf("offered %q", r.Text("info"))
			}
		})
	}
}

// What the machines before need counts, and one that was made smaller counts
// with its smaller size.
func TestRun(t *testing.T) {
	b := New(Options{Platform: host(3072)})
	r := &uitest.Recorder{}
	if _, err := b.Admit(t.Context(), r, Size{MemoryMB: 2048}, true); err != nil {
		t.Fatal(err)
	}
	r = &uitest.Recorder{Answers: []string{"2", ""}}
	got, err := b.Admit(t.Context(), r, Size{MemoryMB: 2048}, true)
	if err != nil || got.MemoryMB != 1024 {
		t.Fatalf("%+v, %v", got, err)
	}
	if want := "(and 2.0 GiB by the other machines of this run), 3.0 GiB free"; !strings.Contains(r.Text("warn"), want) {
		t.Errorf("warned %q", r.Text("warn"))
	}
	if got := asked(r); !slices.Equal(got, []string{"Choice [3]: ", "Memory in MB [1024]: "}) {
		t.Errorf("asked %q", got)
	}
	// Nothing is left: the smallest size is offered.
	r = &uitest.Recorder{Answers: []string{"2", ""}}
	if got, err = b.Admit(t.Context(), r, Size{MemoryMB: 1024}, true); err != nil || got.MemoryMB != 128 {
		t.Fatalf("%+v, %v", got, err)
	}
}

func TestNoTerminalAndIgnore(t *testing.T) {
	need := Size{CPUs: 1, MemoryMB: 4096}
	var u ui.UI = silent{&uitest.Recorder{}}
	if _, err := New(Options{Platform: host(1024)}).Admit(t.Context(), u, need, true); !errors.Is(err, ErrResources) {
		t.Errorf("without a terminal: %v", err)
	}
	if said := u.(silent).Text(); !strings.Contains(said, "--ignore-resource-check") || strings.Contains(said, "1)") {
		t.Errorf("said %q", said)
	}

	r := &uitest.Recorder{}
	got, err := New(Options{Platform: host(1024), Ignore: true}).Admit(t.Context(), r, need, true)
	if err != nil || got != need || len(asked(r)) != 0 || !strings.Contains(r.Text("warn"), "Continuing") {
		t.Errorf("ignored: %+v, %v, %q", got, err, r.Text())
	}
}

func TestUnknown(t *testing.T) {
	huge := Size{CPUs: 99, MemoryMB: 1 << 20}
	// A platform that says nothing: nothing is checked.
	if got, err := New(Options{}).Admit(t.Context(), &uitest.Recorder{}, huge, true); err != nil || got != huge {
		t.Errorf("no facts: %+v, %v", got, err)
	}
	// A size that is not known is not checked.
	r := &uitest.Recorder{}
	if _, err := New(Options{Platform: host(1)}).Admit(t.Context(), r, Size{}, true); err != nil || r.Text() != "" {
		t.Errorf("no size: %v, %q", err, r.Text())
	}
	// Memory that cannot be read is said, and only the processors are checked.
	broken := host(0)
	broken.Memory = func() (uint64, uint64, error) { return 0, 0, errors.New("no access") }
	r = &uitest.Recorder{Answers: []string{"1"}}
	if _, err := New(Options{Platform: broken}).Admit(t.Context(), r, huge, true); err != nil {
		t.Fatal(err)
	}
	if w := r.Text("warn"); !strings.Contains(w, "no access") || strings.Contains(w, "Memory:") || !strings.Contains(w, "CPUs: 99") {
		t.Errorf("warned %q", w)
	}
	// Where only the total is known, it is what a machine is compared with.
	total := host(0)
	total.Memory = func() (uint64, uint64, error) { return 0, 8 << 30, nil }
	r = &uitest.Recorder{Answers: []string{""}}
	if _, err := New(Options{Platform: total}).Admit(t.Context(), r, Size{MemoryMB: 16 << 10}, true); !errors.Is(err, ErrResources) {
		t.Errorf("total only: %v", err)
	}
}

// waiting never answers.
type waiting struct {
	*uitest.Recorder
	release chan struct{}
}

func (w waiting) Ask(string) (string, error) {
	<-w.release
	return "", errors.New("released")
}

func TestInterrupt(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	u := waiting{&uitest.Recorder{}, release}
	interrupt := make(chan struct{})
	close(interrupt)
	b := New(Options{Platform: host(1), Interrupt: interrupt})
	if _, err := b.Admit(t.Context(), u, Size{MemoryMB: 4096}, true); !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("interrupt: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := New(Options{Platform: host(1)}).Admit(ctx, u, Size{MemoryMB: 4096}, true); !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("context: %v", err)
	}
}

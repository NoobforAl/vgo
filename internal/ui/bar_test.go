// SPDX-License-Identifier: MIT

package ui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/NoobforAl/vgo/internal/secrets"
)

// fakeClock moves only when a test says so.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// screen is what a terminal shows after the output: "\r" returns to the start
// of the line and text then overwrites it. Color codes take no room.
func screen(out string) string {
	out = strings.ReplaceAll(strings.ReplaceAll(out, "\x1b[32m", ""), "\x1b[0m", "")
	var lines []string
	var line []rune
	col := 0
	for _, c := range out {
		switch c {
		case '\r':
			col = 0
		case '\n':
			lines = append(lines, strings.TrimRight(string(line), " "))
			line, col = nil, 0
		default:
			if col < len(line) {
				line[col] = c
			} else {
				line = append(line, c)
			}
			col++
		}
	}
	lines = append(lines, strings.TrimRight(string(line), " "))
	return strings.Join(lines, "\n")
}

type fixture struct {
	*Renderer
	out   *bytes.Buffer
	clock *fakeClock
}

func newFixture(t *testing.T, width int, change func(*ProgressConfig)) fixture {
	t.Helper()
	f := fixture{out: &bytes.Buffer{}, clock: &fakeClock{now: time.Unix(1000, 0)}}
	cfg := ProgressConfig{
		Style:   ProgressBar,
		Err:     f.out,
		Unicode: true,
		Width:   func() int { return width },
		Now:     f.clock.Now,
		ticks:   make(chan time.Time), // the tests tick by hand
	}
	if change != nil {
		change(&cfg)
	}
	f.Renderer = NewProgress(cfg)
	t.Cleanup(f.Close)
	return f
}

// last is the line at the bottom of the screen.
func (f fixture) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	lines := strings.Split(screen(f.out.String()), "\n")
	return lines[len(lines)-1]
}

const mebi = 1 << 20

func TestSelectProgress(t *testing.T) {
	tests := []struct {
		in   ProgressSelection
		want ProgressStyle
	}{
		{ProgressSelection{StderrTTY: true}, ProgressBar},
		{ProgressSelection{}, ProgressPlain},
		{ProgressSelection{StderrTTY: true, NoProgress: true}, ProgressPlain},
		{ProgressSelection{StderrTTY: true, NoTTY: true}, ProgressPlain},
		{ProgressSelection{StderrTTY: true, MachineReadable: true}, ProgressNone},
		{ProgressSelection{MachineReadable: true, NoProgress: true}, ProgressNone},
	}
	for _, tt := range tests {
		if got := SelectProgress(tt.in); got != tt.want {
			t.Errorf("%+v: got %d, want %d", tt.in, got, tt.want)
		}
	}
}

// download is a task of 79 MiB after 8 seconds at 6 MiB a second.
func download(f fixture) Task {
	task := f.Start("==> default: Downloading box 'local/alpine'", 79*mebi, Bytes)
	for range 8 {
		f.clock.Advance(time.Second)
		task.Add(6 * mebi)
	}
	return task
}

func TestBarAtWidths(t *testing.T) {
	const bar20 = "████████████░░░░░░░░"
	const bar10 = "██████░░░░"
	tests := []struct {
		width int
		want  string
	}{
		{100, "    " + bar20 + "   60%  48.0/79.0 MiB  6.0 MiB/s  eta 6s"},
		{65, "    " + bar20 + "   60%  48.0/79.0 MiB  6.0 MiB/s  eta 6s"},
		{64, "    " + bar20 + "   60%  48.0/79.0 MiB  6.0 MiB/s"},
		{56, "    " + bar20 + "   60%  48.0/79.0 MiB"},
		{40, "    " + bar10 + "   60%  48.0/79.0 MiB"},
		{30, "     60%  48.0/79.0 MiB"},
		{12, "     60%  4"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.width), func(t *testing.T) {
			f := newFixture(t, tt.width, nil)
			download(f)
			got := f.last()
			if got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
			if n := utf8.RuneCountInString(got); n >= tt.width {
				t.Errorf("%d columns on a terminal of %d", n, tt.width)
			}
		})
	}
}

func TestBarASCIIAndColor(t *testing.T) {
	f := newFixture(t, 80, func(c *ProgressConfig) { c.Unicode = false })
	download(f)
	if got, want := f.last(), "    [############--------]   60%  48.0/79.0 MiB  6.0 MiB/s  eta 6s"; got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if strings.Contains(f.out.String(), "\x1b") {
		t.Errorf("color without being asked: %q", f.out.String())
	}

	f = newFixture(t, 80, func(c *ProgressConfig) { c.Color = true })
	download(f)
	if !strings.Contains(f.out.String(), "\x1b[32m████████████\x1b[0m░░░░░░░░") {
		t.Errorf("filled part is not colored: %q", f.out.String())
	}
}

func TestBarLifeAndFinish(t *testing.T) {
	f := newFixture(t, 80, nil)
	task := download(f)
	task.Add(31 * mebi)
	f.clock.Advance(time.Second)
	task.Finish(nil)
	task.Finish(errors.New("late"))
	task.Add(mebi)
	task.Set(1)
	want := "==> default: Downloading box 'local/alpine'\n" +
		"==> default: Downloading box 'local/alpine': done, 79.0 MiB in 9s\n"
	if got := screen(f.out.String()); got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
	if f.stop != nil {
		t.Error("the animation goroutine was not stopped")
	}
}

func TestSetDoesNotCountInRate(t *testing.T) {
	f := newFixture(t, 80, nil)
	task := f.Start("resume", 100*mebi, Bytes)
	task.Set(50 * mebi)
	f.clock.Advance(2 * time.Second)
	task.Add(4 * mebi)
	want := "    ██████████░░░░░░░░░░   54%  54.0/100.0 MiB  2.0 MiB/s  eta 23s"
	if got := f.last(); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestRateFollowsRecentSpeed(t *testing.T) {
	f := newFixture(t, 80, nil)
	task := f.Start("x", 1000*mebi, Bytes)
	for range 20 {
		f.clock.Advance(time.Second)
		task.Add(10 * mebi)
	}
	// The transfer stalls; after the window the rate is gone, not averaged.
	for range 8 {
		f.clock.Advance(time.Second)
		f.tick()
	}
	if got := f.last(); strings.Contains(got, "MiB/s") || strings.Contains(got, "eta") {
		t.Errorf("stalled transfer still shows a rate: %q", got)
	}
}

func TestSpinner(t *testing.T) {
	f := newFixture(t, 80, nil)
	task := f.Start("fetch", 0, Bytes)
	if got, want := f.last(), "    |  0.0 MiB  0s"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	f.clock.Advance(time.Second)
	task.Add(11 * mebi)
	if got, want := f.last(), "    -  11.0 MiB  11.0 MiB/s  1s"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	f.clock.Advance(100 * time.Millisecond)
	f.tick()
	if got := f.last(); !strings.HasPrefix(got, "    \\  11.0 MiB") {
		t.Errorf("the spinner did not move: %q", got)
	}
}

func TestSteps(t *testing.T) {
	f := newFixture(t, 80, nil)
	task := f.Start("==> default: Setting up", 5, Steps)
	f.clock.Advance(125 * time.Second)
	task.Add(2)
	if got, want := f.last(), "    [2/5]  ████████░░░░░░░░░░░░   40%  2m05s"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	task.Add(3)
	task.Finish(nil)
	if got := screen(f.out.String()); !strings.Contains(got, "==> default: Setting up: done, [5/5] in 2m05s\n") {
		t.Errorf("got %q", got)
	}

	unknown := f.Start("waiting", 0, Steps)
	unknown.Add(3)
	f.clock.Advance(time.Second)
	f.tick()
	if got, want := f.last(), "    [3]  -  1s"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestThrottle(t *testing.T) {
	f := newFixture(t, 80, nil)
	task := f.Start("x", 100, Bytes)
	before := f.out.Len()
	for range 50 {
		task.Add(1)
	}
	f.tick()
	if f.out.Len() != before {
		t.Errorf("redrawn without time passing: %q", f.out.String()[before:])
	}
	f.clock.Advance(redrawEvery)
	task.Add(1)
	if got := strings.Count(f.out.String()[before:], "\r"); got != 1 {
		t.Errorf("%d redraws, want 1", got)
	}
}

func TestAnimationRuns(t *testing.T) {
	ticks := make(chan time.Time)
	f := newFixture(t, 80, func(c *ProgressConfig) { c.ticks = ticks })
	f.Start("x", 0, Bytes)
	f.clock.Advance(2 * time.Second)
	ticks <- time.Time{}
	ticks <- time.Time{} // taken only after the first tick was handled
	if got, want := f.last(), "    |  0.0 MiB  2s"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestMessagesWhileActive(t *testing.T) {
	f := newFixture(t, 80, nil)
	// Standard output is the same terminal, so both streams share a screen.
	u := New(Basic, Config{Out: f.Writer(f.out), Err: f.Writer(f.out)})
	task := f.Start("Downloading", 100*mebi, Bytes)
	task.Add(50 * mebi)
	u.Info("A message longer than nothing, written while the bar is shown.")
	u.Error("an error")
	lines := strings.Split(screen(f.out.String()), "\n")
	want := []string{
		"Downloading",
		"A message longer than nothing, written while the bar is shown.",
		"an error",
		"    ██████████░░░░░░░░░░   50%  50.0/100.0 MiB",
	}
	if !slices.Equal(lines, want) {
		t.Fatalf("got %q, want %q", lines, want)
	}
	task.Finish(errors.New("boom"))
	got := screen(f.out.String())
	if !strings.HasSuffix(got, "an error\nDownloading: failed after 0s\n") {
		t.Errorf("got %q", got)
	}
}

func TestNoBarAfterAPrompt(t *testing.T) {
	f := newFixture(t, 80, nil)
	w := f.Writer(f.out)
	task := f.Start("work", 10, Bytes)
	if _, err := io.WriteString(w, "Continue? "); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Second)
	task.Add(1)
	if got := f.last(); got != "Continue?" {
		t.Errorf("the bar overwrote the question: %q", got)
	}
	task.Finish(nil)
	if got := screen(f.out.String()); !strings.HasSuffix(got, "Continue?\nwork: done, 0.0 MiB in 1s\n") {
		t.Errorf("got %q", got)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestWriterError(t *testing.T) {
	f := newFixture(t, 80, nil)
	if _, err := f.Writer(failingWriter{}).Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("error = %v", err)
	}
}

func TestSeveralTasks(t *testing.T) {
	f := newFixture(t, 100, nil)
	first := f.Start("first", 10*mebi, Bytes)
	second := f.Start("a second task with a very long name indeed", 10*mebi, Bytes)
	first.Add(mebi)
	f.clock.Advance(time.Second)
	second.Add(5 * mebi)
	want := "    a second task with a very l...  ██████████░░░░░░░░░░   50%  5.0/10.0 MiB  5.0 MiB/s  (+1 more)"
	if got := f.last(); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	second.Finish(nil)
	if got := f.last(); !strings.Contains(got, "1.0/10.0 MiB") || strings.Contains(got, "more") {
		t.Errorf("the remaining task is not shown alone: %q", got)
	}
	first.Finish(nil)
	want = "first\n" +
		"a second task with a very long name indeed\n" +
		"a second task with a very long name indeed: done, 5.0 MiB in 1s\n" +
		"first: done, 1.0 MiB in 1s\n"
	if got := screen(f.out.String()); got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestConcurrentTasks(t *testing.T) {
	out := &bytes.Buffer{}
	r := NewProgress(ProgressConfig{Style: ProgressBar, Err: out, Width: func() int { return 60 }})
	defer r.Close()
	w := r.Writer(out)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			task := r.Start(fmt.Sprintf("task %d", i), 100, Bytes)
			for j := range 100 {
				task.Add(1)
				if j%25 == 0 {
					fmt.Fprintf(w, "message %d.%d\n", i, j)
				}
			}
			task.Finish(nil)
		})
	}
	wg.Wait()
	got := screen(out.String())
	for line := range strings.SplitSeq(strings.TrimSuffix(got, "\n"), "\n") {
		if !strings.HasPrefix(line, "task ") && !strings.HasPrefix(line, "message ") {
			t.Errorf("corrupted line %q", line)
		}
	}
	if n := strings.Count(got, "\n"); n != 8*2+8*4 {
		t.Errorf("%d lines", n)
	}
}

func TestPlain(t *testing.T) {
	s := &secrets.Scrubber{}
	s.Add("hunter2")
	f := newFixture(t, 80, func(c *ProgressConfig) { c.Style, c.Scrubber, c.Color = ProgressPlain, s, true })
	if w := f.Writer(f.out); w != io.Writer(f.out) {
		t.Error("a plain display wraps writers")
	}
	a := f.Start("Downloading hunter2\x1b[2J\nnow", 10*mebi, Bytes)
	f.clock.Advance(time.Second)
	a.Add(5 * mebi)
	f.tick()
	a.Set(10 * mebi)
	a.Finish(nil)
	b := f.Start("Unpacking", 0, Steps)
	b.Finish(errors.New("hunter2 failed"))
	want := "Downloading ***** [2J now\n" +
		"Downloading ***** [2J now: done, 10.0 MiB in 1s\n" +
		"Unpacking\n" +
		"Unpacking: failed after 0s\n"
	if got := f.out.String(); got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestNone(t *testing.T) {
	f := newFixture(t, 80, func(c *ProgressConfig) { c.Style = ProgressNone })
	task := f.Start("x", 10, Bytes)
	task.Add(1)
	task.Set(2)
	task.Finish(nil)
	if f.out.Len() != 0 {
		t.Errorf("wrote %q", f.out.String())
	}
}

func TestClose(t *testing.T) {
	f := newFixture(t, 80, nil)
	task := f.Start("x", 10, Bytes)
	f.Close()
	task.Finish(nil)
	if got := screen(f.out.String()); got != "x\n" {
		t.Errorf("got %q", got)
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second:              "0s",
		59 * time.Second:          "59s",
		time.Minute:               "1m00s",
		time.Hour + 2*time.Minute: "1h02m",
	} {
		if got := formatDuration(d); got != want {
			t.Errorf("%v: got %q, want %q", d, got, want)
		}
	}
}

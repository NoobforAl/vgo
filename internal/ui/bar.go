// SPDX-License-Identifier: MIT

package ui

import (
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/NoobforAl/vgo/internal/secrets"
)

// ProgressStyle is how long work is shown.
type ProgressStyle int

const (
	// ProgressNone shows nothing.
	ProgressNone ProgressStyle = iota
	// ProgressPlain writes one line when a task starts and one when it ends.
	ProgressPlain
	// ProgressBar also redraws a line with a bar while tasks run.
	ProgressBar
)

// ProgressSelection is what decides the progress style.
type ProgressSelection struct {
	MachineReadable bool
	NoTTY           bool
	NoProgress      bool // the bar was turned off
	StderrTTY       bool
}

// SelectProgress picks the style. Machine-readable output has no progress at
// all; a bar needs a terminal and a user who wants it.
func SelectProgress(s ProgressSelection) ProgressStyle {
	switch {
	case s.MachineReadable:
		return ProgressNone
	case s.NoProgress || s.NoTTY || !s.StderrTTY:
		return ProgressPlain
	}
	return ProgressBar
}

// ProgressConfig is where and how progress is drawn.
type ProgressConfig struct {
	Style    ProgressStyle
	Err      io.Writer  // nil means os.Stderr
	Color    bool       // color the bar
	Unicode  bool       // draw the bar with block characters, not ASCII
	Width    func() int // columns of the terminal; nil or 0 means 80
	Scrubber *secrets.Scrubber
	Now      func() time.Time // nil means time.Now

	ticks <-chan time.Time // drives the animation in tests; nil means a timer
}

const (
	// redrawEvery is the least time between two redraws of the bar.
	redrawEvery = 100 * time.Millisecond
	// rateWindow is how far back the transfer rate looks.
	rateWindow   = 5 * time.Second
	defaultWidth = 80
	maxStep      = 32 // most runes of the current step
)

// Renderer is the Progress of a terminal (ADR-025). One line at the bottom
// shows the newest running task. Other output must go through Writer, so that
// it does not mix with that line. It is safe for use by several goroutines.
type Renderer struct {
	cfg ProgressConfig

	mu      sync.Mutex
	tasks   []*barTask // running, oldest first
	shown   int        // columns taken by the bar line on the screen
	midLine bool       // the last output did not end its line
	drawn   time.Time  // when the bar line was last drawn
	stop    chan struct{}
}

type sample struct {
	at    time.Time
	moved int64
}

type barTask struct {
	r       *Renderer
	label   string
	step    string // what is being done now
	unit    Unit
	total   int64 // zero when unknown
	done    int64
	moved   int64 // units counted by Add, which the rate is made of
	started time.Time
	samples []sample
	over    bool
}

// NewProgress returns a renderer for cfg.
func NewProgress(cfg ProgressConfig) *Renderer {
	if cfg.Err == nil {
		cfg.Err = os.Stderr
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Renderer{cfg: cfg}
}

// Start begins one task and writes its label on a line of its own.
func (r *Renderer) Start(label string, total int64, unit Unit) Task {
	if r.cfg.Style == ProgressNone {
		return Discard.Start(label, total, unit)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.cfg.Now()
	t := &barTask{
		r: r, label: label, unit: unit, total: max(total, 0),
		started: now, samples: []sample{{at: now}},
	}
	r.erase()
	r.writeLine(r.clean(label))
	r.tasks = append(r.tasks, t)
	r.draw(now)
	if r.cfg.Style == ProgressBar && r.stop == nil {
		r.stop = make(chan struct{})
		go r.animate(r.stop)
	}
	return t
}

// Writer returns a writer to w that keeps the bar line out of the way: the line
// is removed before each write and drawn again after it. Use it for every
// stream that reaches the same terminal. Without a bar it returns w.
func (r *Renderer) Writer(w io.Writer) io.Writer {
	if r.cfg.Style != ProgressBar {
		return w
	}
	return aside{r: r, w: w}
}

// Close removes the bar line and ends every task without a message.
func (r *Renderer) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.erase()
	for _, t := range r.tasks {
		t.over = true
	}
	r.tasks = nil
	r.idle()
}

type aside struct {
	r *Renderer
	w io.Writer
}

func (a aside) Write(p []byte) (int, error) {
	a.r.mu.Lock()
	defer a.r.mu.Unlock()
	a.r.erase()
	n, err := a.w.Write(p)
	if n > 0 {
		a.r.midLine = p[n-1] != '\n'
	}
	a.r.draw(a.r.cfg.Now())
	if err != nil {
		return n, fmt.Errorf("writing next to the progress bar: %w", err)
	}
	return n, nil
}

// animate redraws while tasks run, so that the spinner, the times and the rate
// move even when nothing is counted.
func (r *Renderer) animate(stop <-chan struct{}) {
	ticks := r.cfg.ticks
	if ticks == nil {
		ticker := time.NewTicker(redrawEvery)
		defer ticker.Stop()
		ticks = ticker.C
	}
	for {
		select {
		case <-stop:
			return
		case <-ticks:
			r.tick()
		}
	}
}

func (r *Renderer) tick() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refresh()
}

// idle stops the animation when no task is left. The caller holds mu.
func (r *Renderer) idle() {
	if len(r.tasks) == 0 && r.stop != nil {
		close(r.stop)
		r.stop = nil
	}
}

// refresh redraws if the last drawing is old enough. The caller holds mu.
func (r *Renderer) refresh() {
	if now := r.cfg.Now(); now.Sub(r.drawn) >= redrawEvery {
		r.draw(now)
	}
}

// emit writes to the terminal. There is nowhere to report a failed write.
func (r *Renderer) emit(s string) { _, _ = io.WriteString(r.cfg.Err, s) }

// writeLine writes a line that stays on the screen. The bar line must have been
// erased.
func (r *Renderer) writeLine(s string) {
	if r.midLine {
		s = "\n" + s
		r.midLine = false
	}
	r.emit(s + "\n")
}

func (r *Renderer) erase() {
	if r.shown > 0 {
		r.emit("\r" + strings.Repeat(" ", r.shown) + "\r")
		r.shown = 0
	}
}

// draw draws the bar line over the one on the screen. It draws nothing while
// other output, such as a question, has not ended its line.
func (r *Renderer) draw(now time.Time) {
	if r.cfg.Style != ProgressBar || r.midLine || len(r.tasks) == 0 {
		return
	}
	t := r.tasks[len(r.tasks)-1]
	t.observe(now)
	text, cols := r.line(t, now)
	r.emit("\r" + text + strings.Repeat(" ", max(r.shown-cols, 0)))
	r.shown, r.drawn = cols, now
}

// clean makes a label safe for one line of a terminal.
func (r *Renderer) clean(label string) string {
	return strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return ' '
		}
		return c
	}, r.cfg.Scrubber.Scrub(label))
}

// layout is how much of a line is shown; narrow terminals get less.
type layout struct {
	bar   int // cells of the bar, zero for none
	label int // most runes of the label, shown only with several tasks
	extra int // 2 is rate and time, 1 is rate or time only, 0 is neither
}

var layouts = []layout{
	{20, 30, 2},
	{20, 30, 1},
	{20, 30, 0},
	{20, 12, 0},
	{10, 12, 0},
	{10, 0, 0},
	{0, 0, 0},
}

// line returns the bar line for t and the columns it takes. The last column of
// the terminal is left empty, because writing there can wrap the cursor.
func (r *Renderer) line(t *barTask, now time.Time) (string, int) {
	width := 0
	if r.cfg.Width != nil {
		width = r.cfg.Width()
	}
	if width <= 0 {
		width = defaultWidth
	}
	limit := max(width-1, 1)
	var text, bar string
	for _, l := range layouts {
		text, bar = r.compose(t, now, l)
		if cols := utf8.RuneCountInString(text); cols <= limit {
			if r.cfg.Color && bar != "" {
				text = strings.Replace(text, bar, "\x1b[32m"+bar+"\x1b[0m", 1)
			}
			return text, cols
		}
	}
	// The narrowest layout has no bar, so cutting it cuts no color codes.
	return string([]rune(text)[:limit]), limit
}

// compose returns the line without color, and the filled part of its bar.
func (r *Renderer) compose(t *barTask, now time.Time, l layout) (line, filled string) {
	var parts []string
	several := len(r.tasks) > 1
	if several && l.label > 0 {
		label := []rune(r.clean(t.label))
		if len(label) > l.label {
			label = append(label[:l.label-3], '.', '.', '.')
		}
		parts = append(parts, string(label))
	}
	if t.unit == Steps {
		if t.total > 0 {
			parts = append(parts, fmt.Sprintf("[%d/%d]", t.done, t.total))
		} else {
			parts = append(parts, fmt.Sprintf("[%d]", t.done))
		}
	}
	// The step is the first thing to go when the line is too long, which is
	// what the narrower layouts are for.
	if t.step != "" && l.extra > 0 {
		step := []rune(r.clean(t.step))
		if len(step) > maxStep {
			step = append(step[:maxStep-3], '.', '.', '.')
		}
		parts = append(parts, string(step))
	}
	elapsed := now.Sub(t.started)
	if t.total > 0 {
		done := min(max(t.done, 0), t.total)
		fraction := float64(done) / float64(t.total)
		if l.bar > 0 {
			var bar string
			bar, filled = r.drawBar(int(fraction*float64(l.bar)), l.bar)
			parts = append(parts, bar)
		}
		parts = append(parts, fmt.Sprintf("%3d%%", int(fraction*100)))
	} else {
		const frames = `|/-\`
		parts = append(parts, string(frames[int(elapsed/redrawEvery)%len(frames)]))
	}

	if t.unit == Steps {
		if l.extra > 0 {
			parts = append(parts, formatDuration(elapsed))
		}
	} else {
		if t.total > 0 {
			parts = append(parts, fmt.Sprintf("%.1f/%.1f MiB", mib(t.done), mib(t.total)))
		} else {
			parts = append(parts, fmt.Sprintf("%.1f MiB", mib(t.done)))
		}
		rate := t.rate(now)
		if l.extra > 0 && rate > 0 {
			parts = append(parts, fmt.Sprintf("%.1f MiB/s", rate/(1<<20)))
		}
		switch {
		case l.extra < 2:
		case t.total <= 0:
			parts = append(parts, formatDuration(elapsed))
		case rate > 0 && t.done < t.total:
			// An estimate of days says only that the transfer has stalled.
			if left := float64(t.total-t.done) / rate; left < 100*3600 {
				parts = append(parts, "eta "+formatDuration(time.Duration(math.Ceil(left))*time.Second))
			}
		}
	}
	if several {
		parts = append(parts, fmt.Sprintf("(+%d more)", len(r.tasks)-1))
	}
	return "    " + strings.Join(parts, "  "), filled
}

// drawBar returns a bar of width cells with n of them filled, and the filled
// part on its own.
func (r *Renderer) drawBar(n, width int) (bar, filled string) {
	if r.cfg.Unicode {
		filled = strings.Repeat("█", n)
		return filled + strings.Repeat("░", width-n), filled
	}
	filled = strings.Repeat("#", n)
	return "[" + filled + strings.Repeat("-", width-n) + "]", filled
}

func mib(n int64) float64 { return float64(n) / (1 << 20) }

// formatDuration writes whole seconds as "5s", "2m05s" or "1h02m".
func formatDuration(d time.Duration) string {
	s := int64(max(d, 0) / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm%02ds", s/60, s%60)
	}
	return fmt.Sprintf("%dh%02dm", s/3600, s%3600/60)
}

// observe records how much had moved at now and forgets what is too old.
func (t *barTask) observe(now time.Time) {
	if now.Sub(t.samples[len(t.samples)-1].at) >= redrawEvery {
		t.samples = append(t.samples, sample{at: now, moved: t.moved})
	}
	// One sample at least as old as the window is kept, to measure from.
	for len(t.samples) > 1 && now.Sub(t.samples[1].at) >= rateWindow {
		t.samples = t.samples[1:]
	}
}

// rate is the units per second over the window, or zero when too little time
// has passed to say.
func (t *barTask) rate(now time.Time) float64 {
	first := t.samples[0]
	span := now.Sub(first.at)
	if span < 500*time.Millisecond {
		return 0
	}
	return float64(t.moved-first.moved) / span.Seconds()
}

// Add counts n more units as done.
func (t *barTask) Add(n int64) {
	t.r.mu.Lock()
	defer t.r.mu.Unlock()
	if t.over {
		return
	}
	t.done += n
	t.moved += max(n, 0)
	t.r.refresh()
}

// Describe names what is being done now.
func (t *barTask) Describe(step string) {
	t.r.mu.Lock()
	defer t.r.mu.Unlock()
	if t.over {
		return
	}
	t.step = step
	t.r.draw(t.r.cfg.Now())
}

// Set says how many units are done. The jump does not count towards the rate.
func (t *barTask) Set(done int64) {
	t.r.mu.Lock()
	defer t.r.mu.Unlock()
	if t.over {
		return
	}
	t.done = max(done, 0)
	t.r.refresh()
}

// Finish ends the task and writes how it went. The error itself is left to the
// caller to report. Calls after the first do nothing.
func (t *barTask) Finish(err error) {
	r := t.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if t.over {
		return
	}
	t.over = true
	r.tasks = slices.DeleteFunc(r.tasks, func(x *barTask) bool { return x == t })
	now := r.cfg.Now()
	took := formatDuration(now.Sub(t.started))
	text := r.clean(t.label) + ": "
	switch {
	case err != nil:
		text += "failed after " + took
	case t.unit == Steps && t.total > 0:
		text += fmt.Sprintf("done, [%d/%d] in %s", t.done, t.total, took)
	case t.unit == Bytes && t.done > 0:
		text += fmt.Sprintf("done, %.1f MiB in %s", mib(t.done), took)
	default:
		text += "done in " + took
	}
	r.erase()
	r.writeLine(text)
	r.draw(now)
	r.idle()
}

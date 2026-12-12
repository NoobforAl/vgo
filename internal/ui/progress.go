package ui

// Unit says what a task counts.
type Unit int

// The units of a task.
const (
	Bytes Unit = iota + 1
	Steps
)

// Progress shows long work to the user (ADR-025).
type Progress interface {
	// Start begins one task. A total of zero or less is unknown.
	Start(label string, total int64, unit Unit) Task
}

// Task is one piece of work being shown. It is safe for use by several
// goroutines.
type Task interface {
	// Add counts n more units as done.
	Add(n int64)
	// Set says how many units are done, as when a download continues.
	Set(done int64)
	// Describe names what is being done now, such as the current step.
	Describe(step string)
	// Finish ends the task. A nil error is success.
	Finish(err error)
}

// Discard shows nothing. It is for callers that have no user, such as tests.
var Discard Progress = discard{}

type discard struct{}

func (discard) Start(string, int64, Unit) Task { return discard{} }
func (discard) Add(int64)                      {}
func (discard) Set(int64)                      {}
func (discard) Describe(string)                {}
func (discard) Finish(error)                   {}

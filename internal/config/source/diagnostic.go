package source

import (
	"fmt"
	"strings"
)

// Severity says whether a diagnostic stops loading.
type Severity int

// The severities.
const (
	Error Severity = iota + 1
	Warning
)

// Diagnostic is one problem found in a configuration.
type Diagnostic struct {
	Severity Severity
	Pos      Pos
	Machine  string // empty when not about one machine
	Message  string
	// NotImplemented says that Vagrant has the feature and vgo does not yet.
	NotImplemented bool
}

// String renders "file:line:column: message", leaving out what is unknown.
func (d Diagnostic) String() string {
	var b strings.Builder
	if d.Pos.File != "" {
		b.WriteString(d.Pos.File)
		if d.Pos.Line > 0 {
			fmt.Fprintf(&b, ":%d", d.Pos.Line)
			if d.Pos.Column > 0 {
				fmt.Fprintf(&b, ":%d", d.Pos.Column)
			}
		}
		b.WriteString(": ")
	}
	if d.Machine != "" {
		fmt.Fprintf(&b, "machine %q: ", d.Machine)
	}
	b.WriteString(d.Message)
	return b.String()
}

// Diagnostics is a list of problems. As an error it reports all of them.
type Diagnostics []Diagnostic

// Error joins the diagnostics, one per line.
func (d Diagnostics) Error() string {
	lines := make([]string, len(d))
	for i, x := range d {
		lines[i] = x.String()
	}
	return strings.Join(lines, "\n")
}

// HasErrors reports whether any diagnostic stops loading.
func (d Diagnostics) HasErrors() bool {
	for _, x := range d {
		if x.Severity == Error {
			return true
		}
	}
	return false
}

// Errorf returns a single error diagnostic as Diagnostics.
func Errorf(pos Pos, format string, args ...any) Diagnostics {
	return Diagnostics{{Severity: Error, Pos: pos, Message: fmt.Sprintf(format, args...)}}
}

// NotImplemented reports whether an error is about a feature of Vagrant that vgo
// does not have yet.
func (d Diagnostics) NotImplemented() bool {
	for _, x := range d {
		if x.Severity == Error && x.NotImplemented {
			return true
		}
	}
	return false
}

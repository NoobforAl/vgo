// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package ui

// Mode is a style of output.
type Mode int

const (
	// Colored wraps messages in terminal colors.
	Colored Mode = iota
	// Basic writes messages as they are.
	Basic
	// MachineReadable writes comma-separated records.
	MachineReadable
	// NonInteractive is Basic without the ability to ask questions.
	NonInteractive
)

// Selection is what decides the output mode. The caller fills it from the
// command line, the environment and the terminal.
type Selection struct {
	NoColor         bool // color was turned off
	Color           bool // color was forced on
	MachineReadable bool
	NoTTY           bool
	ColorSupported  bool // the terminal can show color
	StdoutTTY       bool
}

// SelectMode picks the mode. Later rules override earlier ones: the reasons to
// drop color, then forced color, then machine-readable, then no-tty.
func SelectMode(s Selection) Mode {
	mode := Colored
	if s.NoColor || !s.ColorSupported || !s.StdoutTTY {
		mode = Basic
	}
	if s.Color {
		mode = Colored
	}
	if s.MachineReadable {
		mode = MachineReadable
	}
	if s.NoTTY {
		mode = NonInteractive
	}
	return mode
}

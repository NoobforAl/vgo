// Package ui is how vgo talks to the user.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package ui

// UI shows messages and asks questions. Implementations are safe for use by
// several goroutines.
type UI interface {
	// Output, Info, Success and Warn write to standard output.
	Output(msg string)
	Info(msg string)
	Success(msg string)
	Warn(msg string)
	// Error writes to standard error.
	Error(msg string)
	// Detail writes secondary information belonging to the previous message.
	Detail(msg string)
	// Ask prints the question and reads one line. It fails when the UI is not
	// interactive.
	Ask(question string) (string, error)
	// Machine emits a machine-readable record. Only the machine-readable UI
	// shows it.
	Machine(kind string, data ...string)
	// Prefixed returns a UI that marks every line as belonging to target.
	Prefixed(target string) UI
	// Interactive reports whether Ask can work.
	Interactive() bool
}

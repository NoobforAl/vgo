package platform

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// Shielded puts a program in its own process group, which Windows leaves out of
// the console's Ctrl-C.
func Shielded() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

// WithoutTerminal is Shielded: a program on Windows asks in a window of its own
// or not at all.
func WithoutTerminal() *syscall.SysProcAttr { return Shielded() }

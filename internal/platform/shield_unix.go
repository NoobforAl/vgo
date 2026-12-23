//go:build !windows

package platform

import "syscall"

// Shielded puts a program in its own process group, which is not the terminal's
// foreground group and so does not get its signals.
func Shielded() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// WithoutTerminal puts a program in its own session, which has no terminal.
func WithoutTerminal() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

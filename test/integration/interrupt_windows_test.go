//go:build integration && windows

package integration

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// interruptible starts the program in its own process group, so that it can
// be sent a Ctrl-Break, which Go reports as an interrupt, without the test
// receiving it too.
func interruptible(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

// interrupt is Ctrl-C for a program started with interruptible.
func interrupt(cmd *exec.Cmd) error {
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(cmd.Process.Pid)) //nolint:gosec // a pid
}

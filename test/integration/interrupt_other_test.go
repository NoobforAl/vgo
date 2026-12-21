//go:build integration && !windows

package integration

import (
	"os"
	"os/exec"
)

func interruptible(*exec.Cmd) {}

// interrupt is Ctrl-C for a program started with interruptible.
func interrupt(cmd *exec.Cmd) error {
	return cmd.Process.Signal(os.Interrupt)
}

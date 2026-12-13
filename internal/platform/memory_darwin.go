package platform

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// memory returns only the total: macOS has no one number for what is free.
func memory() (available, total uint64, err error) {
	total, err = unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0, 0, fmt.Errorf("read the memory of the computer: %w", err)
	}
	return 0, total, nil
}

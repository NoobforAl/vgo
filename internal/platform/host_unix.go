//go:build linux || darwin

package platform

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func diskFree(path string) (uint64, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return 0, fmt.Errorf("measure the free space of %q: %w", path, err)
	}
	// The field types differ per system, and a block size is never negative.
	return uint64(s.Bavail) * uint64(s.Bsize), nil //nolint:unconvert,gosec // #nosec G115
}

func isAdmin() (bool, error) {
	return os.Geteuid() == 0, nil
}

// EnableColor reports whether colour can be shown on f.
func EnableColor(_ *os.File) bool {
	term := os.Getenv("TERM")
	return term != "" && term != "dumb"
}

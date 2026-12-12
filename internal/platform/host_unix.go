//go:build linux || darwin

package platform

import (
	"os"

	"golang.org/x/sys/unix"
)

func diskFree(path string) (uint64, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return 0, err
	}
	return uint64(s.Bavail) * uint64(s.Bsize), nil //nolint:unconvert // field types differ per OS
}

func isAdmin() (bool, error) {
	return os.Geteuid() == 0, nil
}

// EnableColor reports whether colour can be shown on f.
func EnableColor(_ *os.File) bool {
	term := os.Getenv("TERM")
	return term != "" && term != "dumb"
}

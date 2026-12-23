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
	//nolint:unconvert // the field types differ per system
	return uint64(s.Bavail) * uint64(s.Bsize), nil // #nosec G115 -- a block size is never negative
}

func owner(path string) (uid, gid uint32, err error) {
	var s unix.Stat_t
	if err := unix.Stat(path, &s); err != nil {
		return 0, 0, fmt.Errorf("find the owner of %q: %w", path, err)
	}
	return s.Uid, s.Gid, nil
}

func isAdmin() (bool, error) {
	return os.Geteuid() == 0, nil
}

// EnableColor reports whether colour can be shown on f.
func EnableColor(_ *os.File) bool {
	term := os.Getenv("TERM")
	return term != "" && term != "dumb"
}

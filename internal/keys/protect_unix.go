//go:build !windows

package keys

import (
	"fmt"
	"os"
)

// Protect gives the owner, and nobody else, access to the file or directory.
func Protect(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("protect %q: %w", path, err)
	}
	mode := os.FileMode(0o600)
	if info.IsDir() {
		mode = 0o700
	}
	if err := os.Chmod(path, mode); err != nil {
		return fmt.Errorf("protect %q: %w", path, err)
	}
	return nil
}

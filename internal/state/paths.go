// Package state owns vgo's directories on disk.
package state

import (
	"fmt"
	"path/filepath"

	"github.com/NoobforAl/vgo/internal/platform"
)

// DefaultHomeName and DefaultDotfileName are vgo's own directory names. vgo
// never shares Vagrant's.
const (
	DefaultHomeName    = ".vgo.d"
	DefaultDotfileName = ".vgo"
)

// HomeDir returns the global state directory and what chose it: "VGO_HOME",
// "VAGRANT_HOME" or "default".
func HomeDir(p platform.Platform) (dir, source string, err error) {
	for _, key := range []string{"VGO_HOME", "VAGRANT_HOME"} {
		if v := p.Getenv(key); v != "" {
			abs, absErr := filepath.Abs(v)
			if absErr != nil {
				return "", "", fmt.Errorf("resolve %s: %w", key, absErr)
			}
			return abs, key, nil
		}
	}
	home, err := p.UserHomeDir()
	if err != nil {
		return "", "", fmt.Errorf("find the home directory: %w", err)
	}
	return filepath.Join(home, DefaultHomeName), "default", nil
}

// DotfileName returns the project state directory, which may be relative to the
// project root, and what chose it.
func DotfileName(p platform.Platform) (name, source string) {
	for _, key := range []string{"VGO_DOTFILE_PATH", "VAGRANT_DOTFILE_PATH"} {
		if v := p.Getenv(key); v != "" {
			return v, key
		}
	}
	return DefaultDotfileName, "default"
}

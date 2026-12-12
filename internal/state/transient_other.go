//go:build !windows

package state

// transient is always false: replacing an open file works outside Windows.
func transient(error) bool { return false }

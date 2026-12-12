package state

import (
	"errors"
	"syscall"
)

// errSharingViolation is ERROR_SHARING_VIOLATION, which syscall does not name.
const errSharingViolation = syscall.Errno(32)

// transient reports whether err can come from another process holding the file
// open for a moment.
func transient(err error) bool {
	// A deleted file stays in its directory until the last handle on it closes.
	return errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, errSharingViolation) ||
		errors.Is(err, syscall.ERROR_DIR_NOT_EMPTY)
}

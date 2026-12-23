package platform

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func diskFree(path string) (uint64, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, fmt.Errorf("disk space of %q: %w", path, err)
	}
	var free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, nil, nil); err != nil {
		return 0, fmt.Errorf("disk space of %q: %w", path, err)
	}
	return free, nil
}

func owner(string) (uid, gid uint32, err error) {
	return 0, 0, errors.New("files have no numbers of a user and group on Windows")
}

func isAdmin() (bool, error) {
	return windows.GetCurrentProcessToken().IsElevated(), nil
}

// EnableColor turns on ANSI escape processing for a console and reports whether
// colour can be shown.
func EnableColor(f *os.File) bool {
	h := windows.Handle(f.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		// Not a console: colour works only in terminals that say so.
		_, ansicon := os.LookupEnv("ANSICON")
		return ansicon || os.Getenv("TERM") != ""
	}
	return windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING) == nil
}

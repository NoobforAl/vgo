// Package platform describes the host vgo runs on. It is passed around as a
// value so tests can pretend to be another operating system.
package platform

import (
	"os"
	"runtime"
)

// Platform holds the host facts and lookups other packages need.
type Platform struct {
	OS   string // runtime.GOOS value
	Arch string // runtime.GOARCH value

	LookupEnv   func(key string) (string, bool)
	UserHomeDir func() (string, error)
	Getwd       func() (string, error)
	// DiskFree returns the free bytes on the volume holding path.
	DiskFree func(path string) (uint64, error)
	// IsAdmin reports whether the process has administrator or root rights.
	IsAdmin func() (bool, error)
	// CPUs returns the number of logical processors.
	CPUs func() int
	// Memory returns the physical memory in bytes: all of it, and what is
	// free for new programs. available is 0 where the system does not say.
	Memory func() (available, total uint64, err error)
	// Owner returns the numbers of the user and group a file belongs to.
	Owner func(path string) (uid, gid uint32, err error)
}

// Host returns the real platform.
func Host() Platform {
	return Platform{
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		LookupEnv:   os.LookupEnv,
		UserHomeDir: os.UserHomeDir,
		Getwd:       os.Getwd,
		DiskFree:    diskFree,
		IsAdmin:     isAdmin,
		CPUs:        runtime.NumCPU,
		Memory:      memory,
		Owner:       owner,
	}
}

// Getenv returns the value of key, or "" if it is not set.
func (p Platform) Getenv(key string) string {
	v, _ := p.LookupEnv(key)
	return v
}

// IsSet reports whether key is set, even to an empty string. Vagrant treats
// many variables this way.
func (p Platform) IsSet(key string) bool {
	_, ok := p.LookupEnv(key)
	return ok
}

package platform

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// memoryStatus is MEMORYSTATUSEX of the Windows API, which
// golang.org/x/sys/windows does not wrap.
type memoryStatus struct {
	length               uint32
	memoryLoad           uint32
	totalPhys            uint64
	availPhys            uint64
	totalPageFile        uint64
	availPageFile        uint64
	totalVirtual         uint64
	availVirtual         uint64
	availExtendedVirtual uint64
}

var globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func memory() (available, total uint64, err error) {
	var s memoryStatus
	s.length = uint32(unsafe.Sizeof(s))
	ok, _, callErr := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&s))) // #nosec G103 -- the call fills this structure
	if ok == 0 {
		return 0, 0, fmt.Errorf("read the memory of the computer: %w", callErr)
	}
	return s.availPhys, s.totalPhys, nil
}

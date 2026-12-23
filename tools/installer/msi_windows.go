//nolint:gosec // msi.dll takes pointers and 32-bit lengths; every call is in this file.
package main

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	msiDLL                 = windows.NewLazySystemDLL("msi.dll")
	procOpenDatabase       = msiDLL.NewProc("MsiOpenDatabaseW")
	procOpenView           = msiDLL.NewProc("MsiDatabaseOpenViewW")
	procViewExecute        = msiDLL.NewProc("MsiViewExecute")
	procViewFetch          = msiDLL.NewProc("MsiViewFetch")
	procRecordGetString    = msiDLL.NewProc("MsiRecordGetStringW")
	procCloseHandle        = msiDLL.NewProc("MsiCloseHandle")
	procSummaryInformation = msiDLL.NewProc("MsiGetSummaryInformationW")
	procSummaryProperty    = msiDLL.NewProc("MsiSummaryInfoGetPropertyW")
	procEnumRelated        = msiDLL.NewProc("MsiEnumRelatedProductsW")
)

// upgradeCode ties all versions of vgo together. It is also in vgo.wxs and must
// never change.
const upgradeCode = "{7C0F7A0B-5B0E-4E0C-9D53-3F1A8C2E6D41}"

// msiInfo is what the checks and the winget manifests need from an installer.
type msiInfo struct {
	template    string            // processor and languages, such as "x64;0"
	wordCount   uint32            // bit 3 set: no administrator rights needed
	property    map[string]string // the Property table
	environment map[string]string // the Environment table, name to value
}

func productCode(path string) (string, error) {
	info, err := readMSI(path)
	return info.property["ProductCode"], err
}

// msiHandle is an MSIHANDLE, which is 32 bits on every processor.
type msiHandle uint32

func (h msiHandle) close() { _, _, _ = procCloseHandle.Call(uintptr(h)) }

// call turns the status that every function of msi.dll returns into an error.
//
//go:uintptrescapes
func call(p *windows.LazyProc, args ...uintptr) error {
	if r, _, _ := p.Call(args...); uint32(r) != 0 {
		return fmt.Errorf("%s: %w", p.Name, windows.Errno(r))
	}
	return nil
}

func readMSI(path string) (msiInfo, error) {
	var info msiInfo
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return info, fmt.Errorf("%s: %w", path, err)
	}
	var db msiHandle
	// 0 is MSIDBOPEN_READONLY.
	if err = call(procOpenDatabase, uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&db))); err != nil {
		return info, fmt.Errorf("%s: %w", path, err)
	}
	defer db.close()

	if info.property, err = readPairs(db, "SELECT `Property`, `Value` FROM `Property`"); err != nil {
		return info, fmt.Errorf("%s: %w", path, err)
	}
	if info.environment, err = readPairs(db, "SELECT `Name`, `Value` FROM `Environment`"); err != nil {
		return info, fmt.Errorf("%s: %w", path, err)
	}

	var sum msiHandle
	if err := call(procSummaryInformation, uintptr(db), 0, 0, uintptr(unsafe.Pointer(&sum))); err != nil {
		return info, fmt.Errorf("%s: %w", path, err)
	}
	defer sum.close()
	const pidTemplate, pidWordCount = 7, 15
	var kind uint32
	buf := make([]uint16, 256)
	n := uint32(len(buf))
	if err := call(procSummaryProperty, uintptr(sum), pidTemplate, uintptr(unsafe.Pointer(&kind)), 0, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); err != nil {
		return info, fmt.Errorf("%s: %w", path, err)
	}
	info.template = windows.UTF16ToString(buf)
	if err := call(procSummaryProperty, uintptr(sum), pidWordCount, uintptr(unsafe.Pointer(&kind)), uintptr(unsafe.Pointer(&info.wordCount)), 0, 0, 0); err != nil {
		return info, fmt.Errorf("%s: %w", path, err)
	}
	return info, nil
}

// readPairs runs a query for two text columns.
func readPairs(db msiHandle, query string) (map[string]string, error) {
	q, err := windows.UTF16PtrFromString(query)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	var view msiHandle
	if err := call(procOpenView, uintptr(db), uintptr(unsafe.Pointer(q)), uintptr(unsafe.Pointer(&view))); err != nil {
		return nil, err
	}
	defer view.close()
	if err := call(procViewExecute, uintptr(view), 0); err != nil {
		return nil, err
	}
	pairs := map[string]string{}
	for {
		var rec msiHandle
		err := call(procViewFetch, uintptr(view), uintptr(unsafe.Pointer(&rec)))
		if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
			return pairs, nil
		}
		if err != nil {
			return nil, err
		}
		var col [2]string
		for i := range col {
			buf := make([]uint16, 1024)
			n := uint32(len(buf))
			if err := call(procRecordGetString, uintptr(rec), uintptr(i+1), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); err != nil {
				rec.close()
				return nil, err
			}
			col[i] = windows.UTF16ToString(buf)
		}
		rec.close()
		pairs[col[0]] = col[1]
	}
}

// installedProducts returns the product codes of every vgo that was installed
// from an MSI and that this user can see.
func installedProducts() ([]string, error) {
	code, err := windows.UTF16PtrFromString(upgradeCode)
	if err != nil {
		return nil, fmt.Errorf("upgrade code: %w", err)
	}
	var found []string
	for i := uintptr(0); ; i++ {
		buf := make([]uint16, 39)
		err := call(procEnumRelated, uintptr(unsafe.Pointer(code)), 0, i, uintptr(unsafe.Pointer(&buf[0])))
		if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
			return found, nil
		}
		if err != nil {
			return nil, err
		}
		found = append(found, windows.UTF16ToString(buf))
	}
}

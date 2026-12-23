package main

import (
	"fmt"
	"regexp"
	"strconv"
)

var versionPattern = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)([-+].+)?$`)

// msiVersion returns the x.y.z that Windows Installer compares. It knows
// numbers only, so "-snapshot+abc" or "-rc.1" is cut off: a snapshot of 1.2.3
// and 1.2.3 itself replace each other. full reports whether nothing was cut.
func msiVersion(version string) (v string, full bool, err error) {
	m := versionPattern.FindStringSubmatch(version)
	if m == nil {
		return "", false, fmt.Errorf("version %q is not x.y.z with an optional -suffix or +suffix", version)
	}
	// The limits of Windows Installer's ProductVersion.
	var n [3]uint64
	for i, limit := range []uint64{255, 255, 65535} {
		n[i], err = strconv.ParseUint(m[i+1], 10, 32)
		if err != nil || n[i] > limit {
			return "", false, fmt.Errorf("version %q: Windows Installer allows at most 255.255.65535", version)
		}
	}
	return fmt.Sprintf("%d.%d.%d", n[0], n[1], n[2]), m[4] == "", nil
}

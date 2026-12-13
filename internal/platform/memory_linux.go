package platform

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func memory() (available, total uint64, err error) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, fmt.Errorf("read the memory of the computer: %w", err)
	}
	return parseMeminfo(string(data))
}

// parseMeminfo reads the lines "MemTotal: 16316412 kB" and "MemAvailable:".
func parseMeminfo(text string) (available, total uint64, err error) {
	for line := range strings.Lines(text) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		var into *uint64
		switch fields[0] {
		case "MemTotal:":
			into = &total
		case "MemAvailable:":
			into = &available
		default:
			continue
		}
		kib, parseErr := strconv.ParseUint(fields[1], 10, 64)
		if parseErr != nil {
			return 0, 0, fmt.Errorf("read the memory of the computer: %w", parseErr)
		}
		*into = kib << 10
	}
	if total == 0 {
		return 0, 0, errors.New("read the memory of the computer: /proc/meminfo has no MemTotal")
	}
	return available, total, nil
}

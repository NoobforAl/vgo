package box

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// maxDescription bounds how much of a box's description is read.
const maxDescription = 16 << 20

// The resource types of an OVF file (CIM_ResourceAllocationSettingData).
const (
	resourceCPU    = "3"
	resourceMemory = "4"
)

// Hardware returns the processors and the memory in MB that the machine of a
// VirtualBox box was made with, from the OVF file in dir. Zero means that the
// box does not say, also when it has no OVF file.
func Hardware(dir string) (cpus, memoryMB int, err error) {
	// The file of a VirtualBox box has this name (see the provider).
	path := filepath.Join(dir, "box.ovf")
	f, err := os.Open(path) // #nosec G304 -- a file of an installed box
	if errors.Is(err, fs.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, fmt.Errorf("open the box description: %w", err)
	}
	defer func() { _ = f.Close() }() // reading only

	type item struct {
		ResourceType    string `xml:"ResourceType"`
		VirtualQuantity string `xml:"VirtualQuantity"`
		AllocationUnits string `xml:"AllocationUnits"`
	}
	decoder := xml.NewDecoder(io.LimitReader(f, maxDescription))
	inHardware := false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return cpus, memoryMB, nil
		}
		if err != nil {
			return 0, 0, fmt.Errorf("read the box description %s: %w", path, err)
		}
		switch element := token.(type) {
		case xml.EndElement:
			// Later sections are VirtualBox's own, with other items.
			if element.Name.Local == "VirtualHardwareSection" {
				return cpus, memoryMB, nil
			}
		case xml.StartElement:
			switch {
			case element.Name.Local == "VirtualHardwareSection":
				inHardware = true
			case element.Name.Local == "Item" && inHardware:
				var i item
				if err := decoder.DecodeElement(&i, &element); err != nil {
					return 0, 0, fmt.Errorf("read the box description %s: %w", path, err)
				}
				n, err := strconv.Atoi(strings.TrimSpace(i.VirtualQuantity))
				if err != nil || n <= 0 {
					continue
				}
				switch strings.TrimSpace(i.ResourceType) {
				case resourceCPU:
					cpus = n
				case resourceMemory:
					memoryMB = megabytes(n, i.AllocationUnits)
				}
			}
		}
	}
}

// megabytes turns an amount of memory into MB, or 0 if the unit is not known.
func megabytes(n int, units string) int {
	switch strings.ToLower(strings.ReplaceAll(units, " ", "")) {
	case "", "megabytes", "mb", "byte*2^20":
		return n
	case "gigabytes", "gb", "byte*2^30":
		if n > 1<<20 {
			return 0
		}
		return n << 10
	case "byte*2^10", "kilobytes", "kb":
		return n >> 10
	case "byte", "bytes":
		return n >> 20
	}
	return 0
}

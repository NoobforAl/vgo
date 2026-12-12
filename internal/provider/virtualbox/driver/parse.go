// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package driver

import (
	"regexp"
	"strconv"
	"strings"
)

// Info is what "showvminfo --machinereadable" says about a machine.
type Info struct {
	Name string
	// State is VMState, such as "running" or "poweroff".
	State string
	// Inaccessible: VirtualBox cannot read the settings of the machine.
	Inaccessible bool
	// NICs maps an adapter number to its attachment, such as "nat" or "none".
	NICs map[int]string
	// MACs maps an adapter number to its address, twelve hexadecimal digits.
	MACs map[int]string
	// Shares holds the names of the permanent shared folders.
	Shares                []string
	Forwards              []Forward
	GuestAdditionsVersion string
}

// Forward is one NAT port forwarding rule.
type Forward struct {
	Adapter   int
	Name      string
	Protocol  string
	HostIP    string
	HostPort  int
	GuestIP   string
	GuestPort int
}

var (
	nicKey   = regexp.MustCompile(`^nic(\d+)$`)
	macKey   = regexp.MustCompile(`^macaddress(\d+)$`)
	shareKey = regexp.MustCompile(`^SharedFolderNameMachineMapping\d+$`)
)

// ParseInfo reads the output of "showvminfo --machinereadable".
func ParseInfo(output string) Info {
	info := Info{NICs: map[int]string{}, MACs: map[int]string{}}
	// The rules follow the adapter they belong to.
	adapter := 0
	for line := range strings.Lines(output) {
		key, value, ok := strings.Cut(strings.TrimRight(line, "\r\n"), "=")
		if !ok {
			continue
		}
		key = strings.Trim(key, `"`)
		value = strings.TrimSuffix(strings.TrimPrefix(value, `"`), `"`)
		switch {
		case key == "name":
			info.Name = value
			info.Inaccessible = info.Inaccessible || value == "<inaccessible>"
		case key == "VMState":
			info.State = value
		case key == "GuestAdditionsVersion":
			info.GuestAdditionsVersion, _, _ = strings.Cut(value, " ")
		case nicKey.MatchString(key):
			// The pattern leaves only digits.
			if n, err := strconv.Atoi(key[len("nic"):]); err == nil {
				adapter = n
				info.NICs[n] = value
			}
		case macKey.MatchString(key):
			// The pattern leaves only digits.
			if n, err := strconv.Atoi(key[len("macaddress"):]); err == nil {
				info.MACs[n] = value
			}
		case shareKey.MatchString(key):
			info.Shares = append(info.Shares, value)
		case strings.HasPrefix(key, "Forwarding("):
			if rule, ok := parseForward(adapter, value); ok {
				info.Forwards = append(info.Forwards, rule)
			}
		}
	}
	return info
}

// parseForward reads "name,protocol,hostip,hostport,guestip,guestport". The
// name is taken from what the other five fields leave.
func parseForward(adapter int, value string) (Forward, bool) {
	f := strings.Split(value, ",")
	n := len(f)
	if n < 6 {
		return Forward{}, false
	}
	host, err := strconv.Atoi(f[n-3])
	if err != nil {
		return Forward{}, false
	}
	guest, err := strconv.Atoi(f[n-1])
	if err != nil {
		return Forward{}, false
	}
	return Forward{
		Adapter: adapter, Name: strings.Join(f[:n-5], ","), Protocol: f[n-5],
		HostIP: f[n-4], HostPort: host, GuestIP: f[n-2], GuestPort: guest,
	}, true
}

var listLine = regexp.MustCompile(`^"(.*)" \{([0-9a-fA-F-]+)\}$`)

func parseList(output string) []VM {
	var out []VM
	for line := range strings.Lines(output) {
		if m := listLine.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			out = append(out, VM{Name: m[1], UUID: m[2]})
		}
	}
	return out
}

var machineFolderLine = regexp.MustCompile(`(?im)^Default machine folder:\s+(.+?)\s*$`)

func parseMachineFolder(output string) string {
	if m := machineFolderLine.FindStringSubmatch(output); m != nil {
		return m[1]
	}
	return ""
}

// ImportPlan is what importing an appliance would do.
type ImportPlan struct {
	SuggestedName string
	SettingsFile  string // of the machine under the suggested name
	Disks         []ImportDisk
}

// ImportDisk is a disk the import creates.
type ImportDisk struct {
	Unit string // the number VBoxManage gives the item
	Path string // where it would be written; VirtualBox 7.2 gives a bare name
}

var (
	suggestedName = regexp.MustCompile(`Suggested VM name "(.+?)"`)
	settingsFile  = regexp.MustCompile(`Suggested VM settings file name "(.+?)"`)
	importDisk    = regexp.MustCompile(`(\d+): Hard disk image: source image=.+, target path=(.+),`)
)

func parseImportPlan(output string) ImportPlan {
	var plan ImportPlan
	if m := suggestedName.FindStringSubmatch(output); m != nil {
		plan.SuggestedName = m[1]
	}
	if m := settingsFile.FindStringSubmatch(output); m != nil {
		plan.SettingsFile = m[1]
	}
	for _, m := range importDisk.FindAllStringSubmatch(output, -1) {
		plan.Disks = append(plan.Disks, ImportDisk{Unit: m[1], Path: m[2]})
	}
	return plan
}

var propertyValue = regexp.MustCompile(`(?m)^Value: (.+?)\s*$`)

func parseGuestProperty(output string) string {
	if m := propertyValue.FindStringSubmatch(output); m != nil {
		return m[1]
	}
	return ""
}

var percentage = regexp.MustCompile(`(\d{1,3})%`)

// progressWriter reads the "0%...10%..." VBoxManage writes while importing.
// The first run of them is for reading the appliance and ends with "OK."; the
// one after it is the import.
type progressWriter struct {
	report    func(int)
	importing bool
	tail      string // the end of the output, where a number may be cut
	last      int
}

// Write never fails.
func (w *progressWriter) Write(p []byte) (int, error) {
	if w.report == nil {
		return len(p), nil
	}
	text := w.tail + string(p)
	if !w.importing {
		if _, after, ok := strings.Cut(text, "OK."); ok {
			w.importing, text = true, after
		}
	}
	if w.importing {
		for _, m := range percentage.FindAllStringSubmatch(text, -1) {
			if n, err := strconv.Atoi(m[1]); err == nil && n > w.last && n <= 100 {
				w.last = n
				w.report(n)
			}
		}
	}
	// Enough to hold a cut "100%" or "OK.".
	w.tail = text[max(len(text)-3, 0):]
	return len(p), nil
}

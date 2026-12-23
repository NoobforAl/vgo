// SPDX-License-Identifier: MIT

package driver

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"

	"github.com/NoobforAl/vgo/internal/platform"
)

// registryFile lists the machines VirtualBox knows, in its settings directory.
const registryFile = "VirtualBox.xml"

type registryXML struct {
	Machines []struct {
		UUID string `xml:"uuid,attr"`
		Src  string `xml:"src,attr"`
	} `xml:"Global>MachineRegistry>MachineEntry"`
}

type machineXML struct {
	Snapshots []snapshotXML `xml:"Machine>Snapshot"`
}

type snapshotXML struct {
	Name     string        `xml:"name,attr"`
	Children []snapshotXML `xml:"Snapshots>Snapshot"`
}

// SnapshotNamesFromFiles is Snapshots for shell completion: it reads the files
// VirtualBox keeps and starts no program. Parents come before children. What
// cannot be read gives no names.
func SnapshotNamesFromFiles(p platform.Platform, uuid string) []string {
	dir := settingsDir(p)
	if dir == "" || !ValidID(uuid) {
		return nil
	}
	var registry registryXML
	if !readXML(filepath.Join(dir, registryFile), &registry) {
		return nil
	}
	for _, m := range registry.Machines {
		if !strings.EqualFold(m.UUID, "{"+uuid+"}") {
			continue
		}
		if !filepath.IsAbs(m.Src) {
			m.Src = filepath.Join(dir, m.Src)
		}
		var machine machineXML
		if !readXML(m.Src, &machine) {
			return nil
		}
		return appendNames(nil, machine.Snapshots)
	}
	return nil
}

func appendNames(names []string, snapshots []snapshotXML) []string {
	for _, s := range snapshots {
		names = appendNames(append(names, s.Name), s.Children)
	}
	return names
}

func readXML(path string, into any) bool {
	data, err := os.ReadFile(path)
	return err == nil && xml.Unmarshal(data, into) == nil
}

// settingsDir returns where VirtualBox keeps its settings, looking in the same
// places in the same order, or "" when there is no such directory.
func settingsDir(p platform.Platform) string {
	if dir := p.Getenv("VBOX_USER_HOME"); dir != "" {
		return dir
	}
	home, err := p.UserHomeDir()
	if err != nil {
		return ""
	}
	dirs := []string{filepath.Join(home, ".VirtualBox")}
	switch p.OS {
	case "windows":
	case "darwin":
		dirs = []string{filepath.Join(home, "Library", "VirtualBox")}
	default:
		config := p.Getenv("XDG_CONFIG_HOME")
		if config == "" {
			config = filepath.Join(home, ".config")
		}
		dirs = append(dirs, filepath.Join(config, "VirtualBox"))
	}
	for _, dir := range dirs {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	return ""
}

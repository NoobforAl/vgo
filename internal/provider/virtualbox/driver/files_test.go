// SPDX-License-Identifier: MIT

package driver

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/NoobforAl/vgo/internal/platform"
)

// As VirtualBox 7.2 writes it, without the hardware.
const machineWithSnapshots = `<?xml version="1.0"?>
<VirtualBox xmlns="http://www.virtualbox.org/" version="1.19-windows">
  <Machine uuid="{` + testID + `}" name="web" snapshotFolder="Snapshots">
    <Snapshot uuid="{88e68e51-54c3-4f40-9254-bdd0d75631a5}" name="first" timeStamp="2026-12-23T18:30:46Z">
      <Hardware><CPU count="1"/></Hardware>
      <Snapshots>
        <Snapshot uuid="{84140992-0afc-4164-91c7-577d13d152e2}" name="a &amp; &quot;b&quot; &lt;c&gt;">
          <Snapshots>
            <Snapshot uuid="{ac9de5de-044c-4a24-8951-3deaeea2f13b}" name="na&#xEF;ve"/>
          </Snapshots>
        </Snapshot>
        <Snapshot uuid="{22bf62c4-0dce-4fba-808d-646ea7c027e4}" name="branch"/>
      </Snapshots>
    </Snapshot>
  </Machine>
</VirtualBox>`

func registryWith(src string) string {
	return `<?xml version="1.0"?>
<VirtualBox xmlns="http://www.virtualbox.org/" version="1.12-windows">
  <Global><MachineRegistry>
    <MachineEntry uuid="{11111111-1111-2222-3333-444455556666}" src="other.vbox"/>
    <MachineEntry uuid="{` + testID + `}" src="` + src + `"/>
  </MachineRegistry></Global>
</VirtualBox>`
}

func TestSnapshotNamesFromFiles(t *testing.T) {
	all := []string{"first", `a & "b" <c>`, "naïve", "branch"}
	for _, tt := range []struct {
		name, os, dir string // dir is where the settings are, below the home
		env           map[string]string
		registry      string
		machine       string
		id            string
		want          []string
	}{
		{"Windows", "windows", ".VirtualBox", nil, registryWith("web.vbox"), machineWithSnapshots, testID, all},
		{"Linux", "linux", ".config/VirtualBox", nil, registryWith("web.vbox"), machineWithSnapshots, testID, all},
		{"Linux, old place", "linux", ".VirtualBox", nil, registryWith("web.vbox"), machineWithSnapshots, testID, all},
		{"macOS", "darwin", "Library/VirtualBox", nil, registryWith("web.vbox"), machineWithSnapshots, testID, all},
		{"XDG", "linux", "x/VirtualBox", map[string]string{"XDG_CONFIG_HOME": "x"}, registryWith("web.vbox"), machineWithSnapshots, testID, all},
		{"own place", "windows", "mine", map[string]string{"VBOX_USER_HOME": "mine"}, registryWith("web.vbox"), machineWithSnapshots, testID, all},
		{"no snapshots", "windows", ".VirtualBox", nil, registryWith("web.vbox"), `<VirtualBox><Machine/></VirtualBox>`, testID, nil},
		{"unknown machine", "windows", ".VirtualBox", nil, registryWith("web.vbox"), machineWithSnapshots, "99999999-1111-2222-3333-444455556666", nil},
		{"not an ID", "windows", ".VirtualBox", nil, registryWith("web.vbox"), machineWithSnapshots, "web", nil},
		{"no machine file", "windows", ".VirtualBox", nil, registryWith("gone.vbox"), machineWithSnapshots, testID, nil},
		{"broken machine file", "windows", ".VirtualBox", nil, registryWith("web.vbox"), machineWithSnapshots[:600], testID, nil},
		{"broken registry", "windows", ".VirtualBox", nil, "\x00", machineWithSnapshots, testID, nil},
		{"no VirtualBox", "linux", "elsewhere", nil, registryWith("web.vbox"), machineWithSnapshots, testID, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, filepath.FromSlash(tt.dir))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			for name, content := range map[string]string{registryFile: tt.registry, "web.vbox": tt.machine} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			p := platform.Platform{
				OS:          tt.os,
				UserHomeDir: func() (string, error) { return home, nil },
				LookupEnv: func(k string) (string, bool) {
					if v, ok := tt.env[k]; ok {
						return filepath.Join(home, v), true
					}
					return "", false
				},
			}
			if got := SnapshotNamesFromFiles(p, tt.id); !slices.Equal(got, tt.want) {
				t.Errorf("names = %q, want %q", got, tt.want)
			}
		})
	}
}

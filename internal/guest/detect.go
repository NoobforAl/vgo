// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"context"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/core"
)

// probe prints, on Linux, the release files that say which system it is, and
// then /etc/os-release. It ends with a failure on any other system.
const probe = `if test "$(uname -s)" = Linux; then
  for f in alpine-release arch-release redhat-release SuSE-release debian_version; do
    test ! -r "/etc/$f" || echo "file=$f"
  done
  test ! -r /etc/os-release || cat /etc/os-release
else
  false
fi`

// Detect returns the guest of the machine behind c. configured is
// config.vm.guest; when it is "", the machine is asked.
func Detect(ctx context.Context, c core.Communicator, configured string) (core.Guest, error) {
	if _, ok := c.(core.PowerShellCommunicator); ok {
		return detectWindows(ctx, c, configured)
	}
	if configured != "" {
		name := strings.TrimPrefix(configured, ":")
		if name == "rhel" {
			name = RedHat
		}
		known := []string{Linux, Alpine, Debian, Ubuntu, RedHat, CentOS, Rocky, Alma, Fedora, SUSE, Arch, Amazon}
		if !slices.Contains(known, name) {
			return nil, ErrExplicitNotDetected.With("value", configured)
		}
		return newGuest(name), nil
	}
	var out strings.Builder
	status, err := c.Execute(ctx, core.GuestCommand{Line: probe, Stdout: &out})
	if err != nil {
		return nil, err
	}
	if status != 0 {
		return nil, ErrNotDetected
	}
	return newGuest(identify(out.String())), nil
}

// detectWindows is Detect for a machine whose commands are PowerShell.
func detectWindows(ctx context.Context, c core.Communicator, configured string) (core.Guest, error) {
	switch strings.TrimPrefix(configured, ":") {
	case Windows:
		return newWindows(), nil
	case "":
	default:
		return nil, ErrNotWindows.With("value", configured)
	}
	status, err := c.Execute(ctx, core.GuestCommand{Line: windowsProbe})
	if err != nil {
		return nil, err
	}
	if status != 0 {
		return nil, ErrNotDetected
	}
	return newWindows(), nil
}

// identify names the system from what probe printed. The more particular
// system comes first, and a system made from a known one is that one.
func identify(printed string) string {
	values := map[string]string{}
	var files []string
	for line := range strings.Lines(printed) {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		switch {
		case !found:
		case key == "file":
			files = append(files, value)
		default:
			values[key] = strings.ToLower(strings.Trim(value, `"'`))
		}
	}
	if slices.Contains(files, "alpine-release") {
		return Alpine
	}

	ids := map[string]string{
		"alpine": Alpine, "debian": Debian, "ubuntu": Ubuntu, "rhel": RedHat,
		"centos": CentOS, "rocky": Rocky, "almalinux": Alma, "fedora": Fedora,
		"amzn": Amazon, "arch": Arch, "suse": SUSE, "sles": SUSE, "sled": SUSE,
		"sles_sap": SUSE, "opensuse": SUSE, "opensuse-leap": SUSE, "opensuse-tumbleweed": SUSE,
	}
	if name, ok := ids[values["ID"]]; ok {
		return name
	}
	like := map[string]string{
		"alpine": Alpine, "debian": Debian, "ubuntu": Ubuntu, "rhel": RedHat,
		"centos": RedHat, "fedora": RedHat, "suse": SUSE, "opensuse": SUSE, "arch": Arch,
	}
	for id := range strings.FieldsSeq(values["ID_LIKE"]) {
		if name, ok := like[id]; ok {
			return name
		}
	}
	for _, release := range []struct{ file, name string }{
		{"arch-release", Arch}, {"redhat-release", RedHat},
		{"SuSE-release", SUSE}, {"debian_version", Debian},
	} {
		if slices.Contains(files, release.file) {
			return release.name
		}
	}
	return Linux
}

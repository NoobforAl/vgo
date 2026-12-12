// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/core"
)

var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9][-.A-Za-z0-9]*$`)

// hostsMark ends the line of /etc/hosts that vgo wrote, so that a later name
// replaces it.
const hostsMark = "# vgo hostname"

// SetHostname names the system: the name resolves to a loopback address in
// /etc/hosts and survives a restart. Debian, Ubuntu, Alpine, SUSE and Arch are
// named by the first label, the others by the whole name. Unlike Vagrant it
// restarts no network service: that would touch the interface vgo is connected
// through.
func (g guest) SetHostname(ctx context.Context, c core.Communicator, hostname string) error {
	if !hostnamePattern.MatchString(hostname) {
		return ErrHostname.With("hostname", quote(hostname)).
			With("reason", "use letters, digits, hyphens and dots, starting with a letter or digit")
	}
	short, _, _ := strings.Cut(hostname, ".")
	name := hostname
	switch g.name {
	case Alpine, Debian, Ubuntu, SUSE, Arch:
		name = short
	}

	hosts, err := output(ctx, c, "read /etc/hosts",
		core.GuestCommand{Line: "test ! -e /etc/hosts || cat /etc/hosts"})
	if err != nil {
		return err
	}
	changed, ok := addHost(hosts, hostname, short)
	if !ok {
		return ErrHostname.With("hostname", hostname).
			With("reason", "/etc/hosts uses all of 127.0.1.1 to 127.0.5.1")
	}
	if changed != hosts {
		err = run(ctx, c, "write /etc/hosts",
			core.GuestCommand{Line: strict(writeFile("/etc/hosts", changed, "0644")), Sudo: true})
		if err != nil {
			return err
		}
	}

	set, err := succeeds(ctx, c, `test "$(uname -n)" = `+quote(name)+
		` && test "$(cat /etc/hostname 2>/dev/null)" = `+quote(name), false)
	if err != nil || set {
		return err
	}
	return run(ctx, c, "set the hostname",
		core.GuestCommand{Line: strict(g.hostnameScript(hostname, short, name)), Sudo: true})
}

// hostnameScript sets the name; the values have passed hostnamePattern.
func (g guest) hostnameScript(hostname, short, name string) []string {
	q := quote(name)
	lines := []string{"printf '%s\\n' " + q + " > /etc/hostname"}
	switch {
	case g.name == Alpine:
		return append(lines,
			"hostname -F /etc/hostname",
			"hostname -f > /etc/mailname")
	case g.name == Debian || g.name == Ubuntu:
		return append(lines,
			"printf '%s\\n' "+quote(hostname)+" > /etc/mailname",
			`if command -v hostnamectl >/dev/null && hostnamectl >/dev/null 2>&1; then
  hostnamectl set-hostname `+q+`
else
  hostname -F /etc/hostname
  for s in /etc/init.d/hostname /etc/init.d/hostname.sh; do
    test ! -f "$s" || "$s" start || true
  done
fi`)
	case g.redHat() || g.name == Amazon:
		return append(lines,
			fmt.Sprintf(`test ! -f /etc/sysconfig/network || sed -i 's/\(HOSTNAME=\).*/\1%s/' /etc/sysconfig/network`, hostname),
			fmt.Sprintf(`test ! -d /etc/sysconfig/network-scripts || find /etc/sysconfig/network-scripts -maxdepth 1 -type f -name 'ifcfg-*' | xargs -r sed -i 's/\(DHCP_HOSTNAME=\).*/\1"%s"/'`, short),
			`if command -v hostnamectl >/dev/null && hostnamectl >/dev/null 2>&1; then
  hostnamectl set-hostname --static `+q+`
  hostnamectl set-hostname --transient `+q+`
else
  hostname -F /etc/hostname
fi`)
	}
	if g.name == SUSE {
		lines = append(lines, "printf '%s\\n' "+quote(hostname)+" > /etc/HOSTNAME")
	}
	return append(lines, `if command -v hostnamectl >/dev/null && hostnamectl >/dev/null 2>&1; then
  hostnamectl set-hostname `+q+`
else
  hostname `+q+`
fi`)
}

// addHost returns /etc/hosts with the name in it, in place of one that vgo
// wrote before. A name that is there stays as it is. ok is false when no
// loopback address is free.
func addHost(hosts, hostname, short string) (changed string, ok bool) {
	names := func(line string) []string {
		line, _, _ = strings.Cut(line, "#")
		fields := strings.Fields(line)
		if len(fields) == 0 {
			return nil
		}
		return fields[1:]
	}
	var (
		kept    []string
		removed bool
		present bool
		used    = map[string]bool{}
		before  = -1 // the first line with the short name
	)
	for line := range strings.Lines(hosts) {
		line = strings.TrimSuffix(line, "\n")
		has := slices.Contains(names(line), hostname)
		if strings.HasSuffix(line, hostsMark) && !has {
			removed = true
			continue
		}
		present = present || has
		if fields := strings.Fields(line); len(fields) > 0 {
			used[fields[0]] = true
		}
		if before < 0 && slices.Contains(names(line), short) {
			before = len(kept)
		}
		kept = append(kept, line)
	}
	if present && !removed {
		return hosts, true
	}
	if !present {
		entry := ""
		for i := 1; i <= 5 && entry == ""; i++ {
			if address := fmt.Sprintf("127.0.%d.1", i); !used[address] {
				entry = address + "\t" + hostname
			}
		}
		if entry == "" {
			return "", false
		}
		if short != hostname {
			entry += " " + short
		}
		// The first line with a name decides what "hostname -f" answers.
		if before < 0 {
			before = len(kept)
		}
		kept = slices.Insert(kept, before, entry+" "+hostsMark)
	}
	return strings.Join(kept, "\n") + "\n", true
}

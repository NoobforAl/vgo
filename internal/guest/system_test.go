package guest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/communicator/ssh"
	"github.com/NoobforAl/vgo/internal/core"
)

func TestAddHost(t *testing.T) {
	const own = "127.0.0.1\tlocalhost localhost.localdomain\n"
	for name, test := range map[string]struct {
		hosts, hostname, want string
		full                  bool
	}{
		"a new name": {hosts: own, hostname: "web",
			want: own + "127.0.1.1\tweb # vgo hostname\n"},
		"with a domain": {hosts: own, hostname: "web.example.test",
			want: own + "127.0.1.1\tweb.example.test web # vgo hostname\n"},
		"no last line ending": {hosts: "127.0.0.1 localhost", hostname: "web",
			want: "127.0.0.1 localhost\n127.0.1.1\tweb # vgo hostname\n"},
		"an empty file": {hostname: "web", want: "127.0.1.1\tweb # vgo hostname\n"},
		"there already": {hosts: own + "10.0.0.2 web db\n", hostname: "web", want: own + "10.0.0.2 web db\n"},
		"only in a comment": {hosts: "127.0.0.1 localhost # web\n", hostname: "web",
			want: "127.0.0.1 localhost # web\n127.0.1.1\tweb # vgo hostname\n"},
		"part of another name": {hosts: "127.0.1.1 web-old web.old\n", hostname: "web",
			want: "127.0.1.1 web-old web.old\n127.0.2.1\tweb # vgo hostname\n"},
		"renamed": {hosts: own + "127.0.1.1\told # vgo hostname\n", hostname: "web",
			want: own + "127.0.1.1\tweb # vgo hostname\n"},
		// The first line with "web" decides what hostname -f answers.
		"before the short name": {hosts: own + "127.0.1.1 web\n::1 localhost\n", hostname: "web.example.test",
			want: own + "127.0.2.1\tweb.example.test web # vgo hostname\n127.0.1.1 web\n::1 localhost\n"},
		"no free address": {hosts: "127.0.1.1 a\n127.0.2.1 b\n127.0.3.1 c\n127.0.4.1 d\n127.0.5.1 e\n",
			hostname: "web", full: true},
	} {
		got, ok := addHost(test.hosts, test.hostname, strings.Split(test.hostname, ".")[0], "")
		if ok == test.full || got != test.want {
			t.Errorf("%s: %t %q, want %q", name, ok, got, test.want)
			continue
		}
		if !ok {
			continue
		}
		again, _ := addHost(got, test.hostname, strings.Split(test.hostname, ".")[0], "")
		if again != got {
			t.Errorf("%s: a second time %q", name, again)
		}
	}
}

func TestSetHostname(t *testing.T) {
	const full = "web.example.test"
	for guest, test := range map[string]struct {
		name  string // what the system is called
		lines []string
		not   []string
	}{
		Alpine: {name: "web", lines: []string{"hostname -F /etc/hostname", "hostname -f > /etc/mailname"},
			not: []string{"hostnamectl", "ifdown", "ifup"}},
		Debian: {name: "web", lines: []string{"'" + full + "' > /etc/mailname", "hostnamectl set-hostname 'web'"},
			not: []string{"systemctl restart", "ifdown"}},
		Ubuntu: {name: "web", lines: []string{"hostnamectl set-hostname 'web'"}},
		RedHat: {name: full, lines: []string{`s/\(HOSTNAME=\).*/\1web.example.test/`, `s/\(DHCP_HOSTNAME=\).*/\1"web"/`,
			"hostnamectl set-hostname --static '" + full + "'", "hostnamectl set-hostname --transient '" + full + "'"},
			not: []string{"service network restart", "systemctl restart"}},
		Amazon: {name: full, lines: []string{"hostnamectl set-hostname --static '" + full + "'"}},
		SUSE:   {name: "web", lines: []string{"'" + full + "' > /etc/HOSTNAME", "hostnamectl set-hostname 'web'"}},
		Arch:   {name: "web", lines: []string{"hostnamectl set-hostname 'web'"}, not: []string{"mailname"}},
		Linux:  {name: full, lines: []string{"hostname '" + full + "'"}},
	} {
		t.Run(guest, func(t *testing.T) {
			set := named(t, guest).(core.HostnameSetter)
			c := machine(t,
				rule{when: "cat /etc/hosts", stdout: "127.0.0.1 localhost\n"},
				rule{when: "uname -n", status: 1})
			if err := set.SetHostname(t.Context(), c, full); err != nil {
				t.Fatal(err)
			}
			hosts := c.find("> '/etc/hosts'")
			if !strings.Contains(hosts, "127.0.1.1\t"+full+" web # vgo hostname") {
				t.Errorf("hosts: %s", hosts)
			}
			c.find(`test "$(uname -n)" = '` + test.name + `'`)
			script := c.asked[len(c.asked)-1]
			if !strings.HasPrefix(script, "sudo: (\nset -e\nprintf '%s\\n' '"+test.name+"' > /etc/hostname\n") {
				t.Errorf("script:\n%s", script)
			}
			for _, line := range test.lines {
				if !strings.Contains(script, line) {
					t.Errorf("no %q in:\n%s", line, script)
				}
			}
			for _, line := range test.not {
				if strings.Contains(script, line) {
					t.Errorf("%q in:\n%s", line, script)
				}
			}
		})
	}
}

func TestSetHostnameChangesNothing(t *testing.T) {
	c := machine(t, rule{when: "cat /etc/hosts", stdout: "127.0.1.1\tweb # vgo hostname\n"})
	if err := named(t, Alpine).(core.HostnameSetter).SetHostname(t.Context(), c, "web"); err != nil {
		t.Fatal(err)
	}
	c.expect("test ! -e /etc/hosts || cat /etc/hosts",
		`test "$(uname -n)" = 'web' && test "$(cat /etc/hostname 2>/dev/null)" = 'web'`)
}

func TestSetHostnameRefuses(t *testing.T) {
	set := named(t, Alpine).(core.HostnameSetter)
	for _, bad := range []string{"", "-n", "a b", "a;reboot", "$(reboot)", "a'b", "a\nb", "a_b", "a/b", ".a"} {
		c := machine(t)
		if err := set.SetHostname(t.Context(), c, bad); !errors.Is(err, ErrHostname) {
			t.Errorf("%q: %v", bad, err)
		}
		c.expect()
	}
}

// mounting answers as a machine where the login user is 1000 and nothing is
// mounted.
func mounting(t *testing.T, more ...rule) *fake {
	t.Helper()
	return machine(t, append(more,
		rule{when: "readlink -f", stdout: "/vagrant\nrootfs / rootfs rw 0 0\n"},
		rule{when: "getent group", stdout: "staff:x:50:\n"},
		rule{when: "id -u", stdout: "1000\n"},
		rule{when: "id -g", stdout: "1001\n"})...)
}

func mounter(t *testing.T) core.SharedFolderMounter {
	t.Helper()
	return named(t, Alpine).(core.SharedFolderMounter)
}

func TestMountSharedFolder(t *testing.T) {
	share := core.SharedMount{Name: "vagrant", GuestPath: "/vagrant"}
	c := mounting(t)
	if err := mounter(t).MountSharedFolder(t.Context(), c, share); err != nil {
		t.Fatal(err)
	}
	c.expect("id -u", "id -g",
		"sudo: mkdir -p -- '/vagrant' && readlink -f -- '/vagrant' && cat /proc/mounts",
		"sudo: mount -t vboxsf -o 'uid=1000,gid=1001,_netdev' 'vagrant' '/vagrant'",
		`sudo: (
set -e
chown 1000:1001 '/vagrant'
if test -x /sbin/initctl && command -v /sbin/init && /sbin/init 2>/dev/null --version | grep upstart; then
  /sbin/initctl emit --no-wait vagrant-mounted MOUNTPOINT='/vagrant'
fi
)`)
}

func TestMountOwnerAndOptions(t *testing.T) {
	for name, test := range map[string]struct {
		share   core.SharedMount
		rules   []rule
		options string
		chown   string
		asked   []string // what is looked up
	}{
		"names": {share: core.SharedMount{Owner: "www", Group: "staff"}, options: "uid=1000,gid=50,_netdev",
			chown: "1000:50", asked: []string{"id -u 'www'", "getent group 'staff'"}},
		"numbers": {share: core.SharedMount{Owner: "33", Group: "34"}, options: "uid=33,gid=34,_netdev", chown: "33:34"},
		"in the options": {share: core.SharedMount{Options: []string{"dmode=755,uid=5", "gid=6", "fmode=644"}},
			options: "dmode=755,fmode=644,uid=5,gid=6,_netdev", chown: "5:6"},
		"read only": {share: core.SharedMount{Options: []string{"ro"}}, options: "ro,uid=1000,gid=1001,_netdev"},
		"a group like the owner": {share: core.SharedMount{Owner: "www", Group: "www"},
			rules: []rule{{when: "getent group", status: 2}}, options: "uid=1000,gid=1001,_netdev", chown: "1000:1001",
			asked: []string{"id -u 'www'", "getent group 'www'", "id -g 'www'"}},
	} {
		t.Run(name, func(t *testing.T) {
			test.share.Name, test.share.GuestPath = "share", "/vagrant"
			c := mounting(t, test.rules...)
			if err := mounter(t).MountSharedFolder(t.Context(), c, test.share); err != nil {
				t.Fatal(err)
			}
			if got := words(t, c.find("mount -t vboxsf")); got[5] != test.options {
				t.Errorf("options %q, want %q", got[5], test.options)
			}
			if test.chown == "" {
				c.absent("chown")
			} else {
				c.find("chown " + test.chown + " ")
			}
			for _, line := range test.asked {
				if !slices.Contains(c.asked, line) {
					t.Errorf("%q was not asked:\n%s", line, c.all())
				}
			}
		})
	}
}

func TestMountedAlready(t *testing.T) {
	const share = "a share"
	for name, test := range map[string]struct {
		table           string
		mounted, umount bool
	}{
		"ours":                {table: `a\040share /srv/a\040b vboxsf rw 0 0`},
		"another share":       {table: `other /srv/a\040b vboxsf rw 0 0`, mounted: true, umount: true},
		"another system":      {table: `tmpfs /srv/a\040b tmpfs rw 0 0`, mounted: true},
		"covered by another":  {table: "a\\040share /srv/a\\040b vboxsf rw 0 0\ntmpfs /srv/a\\040b tmpfs rw 0 0", mounted: true},
		"elsewhere":           {table: `a\040share /srv/a vboxsf rw 0 0`, mounted: true},
		"mounted over others": {table: "tmpfs /srv/a\\040b tmpfs rw 0 0\na\\040share /srv/a\\040b vboxsf rw 0 0"},
	} {
		t.Run(name, func(t *testing.T) {
			// The directory is a link to /srv/a b.
			c := mounting(t, rule{when: "readlink -f", stdout: "/srv/a b\n" + test.table + "\n"})
			err := mounter(t).MountSharedFolder(t.Context(), c, core.SharedMount{Name: share, GuestPath: "/link"})
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(c.all(), "mount -t vboxsf"); got != test.mounted {
				t.Errorf("mounted %t:\n%s", got, c.all())
			}
			if got := strings.Contains(c.all(), "umount '/link'"); got != test.umount {
				t.Errorf("unmounted %t:\n%s", got, c.all())
			}
		})
	}
}

func TestMountRetries(t *testing.T) {
	share := core.SharedMount{Name: "vagrant", GuestPath: "/vagrant"}
	count := func(c *fake, text string) int {
		n := 0
		for _, line := range c.asked {
			if strings.Contains(line, text) {
				n++
			}
		}
		return n
	}
	t.Run("then it works", func(t *testing.T) {
		c := mounting(t, rule{when: "mount -t", status: 32, stderr: "not yet", times: 2})
		if err := mounter(t).MountSharedFolder(t.Context(), c, share); err != nil {
			t.Fatal(err)
		}
		if n := count(c, "mount -t vboxsf"); n != 3 {
			t.Errorf("%d tries", n)
		}
		c.find("chown")
	})
	t.Run("never", func(t *testing.T) {
		c := mounting(t, rule{when: "mount -t", status: 32, stderr: "unknown filesystem type 'vboxsf'\n"})
		err := mounter(t).MountSharedFolder(t.Context(), c, share)
		if !errors.Is(err, ErrMount) || !strings.Contains(err.Error(), "unknown filesystem type") ||
			!strings.Contains(err.Error(), "mount -t vboxsf") {
			t.Fatal(err)
		}
		if n := count(c, "mount -t vboxsf"); n != 4 {
			t.Errorf("%d tries", n)
		}
		c.absent("chown")
	})
	t.Run("a built-in module", func(t *testing.T) {
		c := mounting(t, rule{when: "mount -t", status: 1, stderr: "use mount -cit vboxsf"})
		if err := mounter(t).MountSharedFolder(t.Context(), c, share); err != nil {
			t.Fatal(err)
		}
		c.find("mount -cit vboxsf -o ")
	})
	t.Run("the connection is lost", func(t *testing.T) {
		c := mounting(t, rule{when: "mount -t", err: ssh.ErrDisconnected})
		if err := mounter(t).MountSharedFolder(t.Context(), c, share); !errors.Is(err, ssh.ErrDisconnected) {
			t.Fatal(err)
		}
	})
}

func TestMountHostileValues(t *testing.T) {
	const (
		name      = `a'; reboot $(id) "b"`
		directory = `/mnt/it's a "dir" $(reboot) ; x`
	)
	c := mounting(t)
	err := mounter(t).MountSharedFolder(t.Context(), c, core.SharedMount{
		Name: name, GuestPath: directory + "/", Owner: "o';x", Group: "g $(y)",
		Options: []string{"x=';reboot;'"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"sudo:", "mount", "-t", "vboxsf", "-o", "x=';reboot;',uid=1000,gid=50,_netdev", name, directory}
	if got := words(t, c.find("mount -t")); !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	if got := words(t, c.find("id -u")); !slices.Equal(got, []string{"id", "-u", "o';x"}) {
		t.Errorf("%q", got)
	}
	if got := words(t, c.find("getent")); !slices.Equal(got, []string{"getent", "group", "g $(y)"}) {
		t.Errorf("%q", got)
	}

	for bad, share := range map[string]core.SharedMount{
		"no name":            {GuestPath: "/a"},
		"an option as name":  {Name: "-o", GuestPath: "/a"},
		"a hash on alpine":   {Name: "a#b", GuestPath: "/a"},
		"a line as name":     {Name: "a\nb", GuestPath: "/a"},
		"relative":           {Name: "a", GuestPath: "a"},
		"the root":           {Name: "a", GuestPath: "/x/.."},
		"a line as path":     {Name: "a", GuestPath: "/a\n/b"},
		"an option as owner": {Name: "a", GuestPath: "/a", Owner: "-u"},
		"an option as group": {Name: "a", GuestPath: "/a", Group: "-g"},
		"a line as option":   {Name: "a", GuestPath: "/a", Options: []string{"ro\nrw"}},
		"a uid by name":      {Name: "a", GuestPath: "/a", Options: []string{"uid=root"}},
	} {
		c := mounting(t)
		if err := mounter(t).MountSharedFolder(t.Context(), c, share); !errors.Is(err, ErrSharedFolder) {
			t.Errorf("%s: %v", bad, err)
		}
		c.expect()
	}
}

// Only busybox cuts a share name at "#".
func TestMountHashElsewhere(t *testing.T) {
	c := mounting(t)
	g := named(t, Debian).(core.SharedFolderMounter)
	if err := g.MountSharedFolder(t.Context(), c, core.SharedMount{Name: "a#b", GuestPath: "/vagrant"}); err != nil {
		t.Fatal(err)
	}
	if got := words(t, c.find("mount -t")); got[6] != "a#b" {
		t.Errorf("%q", got)
	}
}

func TestPrepareRsync(t *testing.T) {
	for name, install := range map[string]string{
		Alpine: "apk add --update-cache rsync",
		Ubuntu: "export DEBIAN_FRONTEND=noninteractive && apt-get -yqq update && apt-get -yqq install rsync",
		Rocky:  "if command -v dnf >/dev/null; then dnf -y install rsync; else yum -y install rsync; fi",
		Amazon: "if command -v dnf >/dev/null; then dnf -y install rsync; else yum -y install rsync; fi",
		SUSE:   "zypper -n install rsync",
		Arch:   "pacman -Sy --noconfirm && pacman -S --noconfirm rsync",
		Linux:  "",
	} {
		t.Run(name, func(t *testing.T) {
			prepare := named(t, name).(core.RsyncPreparer)
			answers := []rule{{when: "id -u", stdout: "1000\n"}, {when: "id -g", stdout: "1000\n"}}
			const create = `sudo: mkdir -p -- '/srv/it'\''s here' && chown 1000:1000 '/srv/it'\''s here'`

			c := machine(t, answers...)
			if err := prepare.PrepareRsync(t.Context(), c, "/srv/it's here/"); err != nil {
				t.Fatal(err)
			}
			c.expect("command -v rsync >/dev/null 2>&1", "id -u", "id -g", create)

			c = machine(t, append(answers, rule{when: "command -v rsync", status: 1})...)
			err := prepare.PrepareRsync(t.Context(), c, "/srv/it's here")
			if install == "" {
				if !errors.Is(err, ErrRsyncMissing) {
					t.Fatal(err)
				}
				c.expect("command -v rsync >/dev/null 2>&1")
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			c.expect("command -v rsync >/dev/null 2>&1", "sudo: "+install, "id -u", "id -g", create)

			c = machine(t, rule{when: "command -v rsync", status: 1}, rule{when: install, status: 1, stderr: "no mirror"})
			err = prepare.PrepareRsync(t.Context(), c, "/srv")
			if !errors.Is(err, ErrCommand) || !strings.Contains(err.Error(), "no mirror") {
				t.Fatal(err)
			}
			c.absent("mkdir")
		})
	}
	c := machine(t)
	if err := named(t, Alpine).(core.RsyncPreparer).PrepareRsync(t.Context(), c, "relative"); !errors.Is(err, ErrSharedFolder) {
		t.Error(err)
	}
	c.expect()
}

func TestReboot(t *testing.T) {
	old := rule{when: "boot_id", stdout: "one\n"}
	first := rule{when: "boot_id", stdout: "one\n", times: 1}
	for name, test := range map[string]struct {
		rules   []rule
		command string
		wantErr error
	}{
		"it stops answering": {rules: []rule{first, {when: "boot_id", stdout: "one\n", times: 2},
			{when: "boot_id", err: ssh.ErrDisconnected}}, command: "sudo: systemctl reboot"},
		"it is back already": {rules: []rule{first, {when: "boot_id", stdout: "two\n"}}, command: "sudo: systemctl reboot"},
		"without systemd": {rules: []rule{{when: "/run/systemd", status: 1}, first, {when: "boot_id", err: ssh.ErrDisconnected}},
			command: "sudo: reboot"},
		"the command drops": {rules: []rule{first, {when: "systemctl reboot", err: ssh.ErrDisconnected},
			{when: "boot_id", err: ssh.ErrDisconnected}}, command: "sudo: systemctl reboot"},
		"refused": {rules: []rule{old, {when: "systemctl reboot", status: 1}}, command: "sudo: systemctl reboot",
			wantErr: ErrCommand},
		"it stays up": {rules: []rule{old}, command: "sudo: systemctl reboot", wantErr: ErrRebootTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			g := named(t, Debian).(networked)
			g.rebootPoll, g.rebootTimeout = time.Millisecond, 50*time.Millisecond
			c := machine(t, test.rules...)
			if err := g.Reboot(t.Context(), c); !errors.Is(err, test.wantErr) {
				t.Fatalf("%v, want %v", err, test.wantErr)
			}
			c.find(test.command)
		})
	}
	t.Run("cancelled", func(t *testing.T) {
		g := named(t, Debian).(networked)
		g.rebootPoll = time.Hour
		ctx, cancel := context.WithCancel(t.Context())
		c := machine(t, old)
		go func() {
			time.Sleep(20 * time.Millisecond)
			cancel()
		}()
		if err := g.Reboot(ctx, c); err == nil || errors.Is(err, ErrRebootTimeout) {
			t.Fatal(err)
		}
	})
}

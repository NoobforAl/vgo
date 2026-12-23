package guest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/communicator/ssh"
	"github.com/NoobforAl/vgo/internal/core"
)

// The tests here check which commands are asked for, and what their results
// mean: nothing runs in a shell.

// rule answers the commands that contain a text.
type rule struct {
	when   string
	stdout string
	stderr string
	status int
	err    error
	times  int // how often it answers; 0: always
}

// fake is a machine that answers by rules; a command that no rule names
// succeeds and prints nothing.
type fake struct {
	core.Communicator // unused methods

	t     *testing.T
	rules []rule
	used  []int
	asked []string
}

func machine(t *testing.T, rules ...rule) *fake {
	t.Helper()
	return &fake{t: t, rules: rules, used: make([]int, len(rules))}
}

func (f *fake) Execute(_ context.Context, c core.GuestCommand) (int, error) {
	line := c.Line
	if c.Sudo {
		line = "sudo: " + line
	}
	f.asked = append(f.asked, line)
	for i, r := range f.rules {
		if !strings.Contains(line, r.when) || r.times > 0 && f.used[i] >= r.times {
			continue
		}
		f.used[i]++
		for _, out := range []struct {
			w    io.Writer
			text string
		}{{c.Stdout, r.stdout}, {c.Stderr, r.stderr}} {
			if out.w != nil {
				if _, err := io.WriteString(out.w, out.text); err != nil {
					f.t.Error(err)
				}
			}
		}
		return r.status, r.err
	}
	return 0, nil
}

// all is every command, one after the other.
func (f *fake) all() string { return strings.Join(f.asked, "\n") }

func (f *fake) expect(want ...string) {
	f.t.Helper()
	if got := strings.Join(f.asked, " | "); got != strings.Join(want, " | ") {
		f.t.Errorf("commands %q, want %q", got, want)
	}
}

// find returns the first command that contains the text.
func (f *fake) find(text string) string {
	f.t.Helper()
	for _, line := range f.asked {
		if strings.Contains(line, text) {
			return line
		}
	}
	f.t.Errorf("no command with %q in:\n%s", text, f.all())
	return ""
}

func (f *fake) absent(texts ...string) {
	f.t.Helper()
	for _, text := range texts {
		if strings.Contains(f.all(), text) {
			f.t.Errorf("a command with %q ran:\n%s", text, f.all())
		}
	}
}

// named returns the guest of a name, with no waits.
func named(t *testing.T, name string) core.Guest {
	t.Helper()
	g, err := Detect(t.Context(), nil, name)
	if err != nil {
		t.Fatal(err)
	}
	switch g := g.(type) {
	case guest:
		g.retryDelay, g.rebootPoll = 0, 0
		return g
	case networked:
		g.retryDelay, g.rebootPoll = 0, 0
		return g
	}
	t.Fatalf("guest %T", g)
	return nil
}

func TestConfiguredGuest(t *testing.T) {
	for configured, want := range map[string]string{
		"linux": Linux, "alpine": Alpine, ":alpine": Alpine, "debian": Debian,
		"ubuntu": Ubuntu, "redhat": RedHat, "rhel": RedHat, ":rhel": RedHat, "centos": CentOS,
		"rocky": Rocky, "alma": Alma, "fedora": Fedora, "suse": SUSE, "arch": Arch, "amazon": Amazon,
	} {
		c := machine(t)
		g, err := Detect(t.Context(), c, configured)
		if err != nil || g.Name() != want {
			t.Errorf("%s: %v %v, want %s", configured, g, err, want)
			continue
		}
		c.expect()
		if _, ok := g.(core.NetworkConfigurer); ok != (want != Linux) {
			t.Errorf("%s: sets up networks: %t", configured, ok)
		}
		_, hostname := g.(core.HostnameSetter)
		_, mount := g.(core.SharedFolderMounter)
		_, rsync := g.(core.RsyncPreparer)
		_, reboot := g.(core.Rebooter)
		if !hostname || !mount || !rsync || !reboot {
			t.Errorf("%s: hostname %t, mount %t, rsync %t, reboot %t", configured, hostname, mount, rsync, reboot)
		}
	}
	for _, unknown := range []string{"windows", "void", "opensuse", "Alpine", " "} {
		if _, err := Detect(t.Context(), machine(t), unknown); !errors.Is(err, ErrExplicitNotDetected) {
			t.Errorf("%q: %v", unknown, err)
		}
	}
	for _, name := range []string{"atomic", ":funtoo"} {
		if _, err := Detect(t.Context(), machine(t), name); !errors.Is(err, ErrGuestEnded) {
			t.Errorf("%q: %v", name, err)
		}
	}
}

// What each guest can do: anything else is refused by who asks for it.
func TestCapabilities(t *testing.T) {
	const linux = "hostname network mount rsync reboot"
	for name, want := range map[string]string{
		"alt": linux, "flatcar": linux, "elementary": linux, "gentoo": linux, "kali": linux, "mint": linux,
		"nixos": linux, "photon": linux, "pld": linux, "slackware": linux, "tinycore": linux, "trisquel": linux,
		"bsd": "", "freebsd": "hostname network mount rsync", "dragonflybsd": "hostname network mount rsync",
		"openbsd": "hostname network rsync", "netbsd": "hostname network rsync", "darwin": "hostname network rsync",
		"solaris": "hostname network mount rsync", "solaris11": "hostname network mount rsync",
		"omnios": "hostname network mount rsync", "smartos": "hostname network mount rsync",
		"openwrt": "hostname rsync", "haiku": "hostname rsync", "esxi": "hostname network",
	} {
		g, err := Detect(t.Context(), nil, name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var got []string
		add := func(what string, ok bool) {
			if ok {
				got = append(got, what)
			}
		}
		_, ok := g.(core.HostnameSetter)
		add("hostname", ok)
		_, ok = g.(core.NetworkConfigurer)
		add("network", ok)
		_, ok = g.(core.SharedFolderMounter)
		add("mount", ok)
		_, ok = g.(core.RsyncPreparer)
		add("rsync", ok)
		_, ok = g.(core.Rebooter)
		add("reboot", ok)
		if strings.Join(got, " ") != want {
			t.Errorf("%s can do %q, want %q", name, got, want)
		}
	}
}

func TestDetect(t *testing.T) {
	lost := errors.New("lost")
	for name, test := range map[string]struct {
		answer  rule
		want    string
		wantErr error
	}{
		"alpine":        {answer: rule{stdout: "file=alpine-release\nID=alpine\nVERSION_ID=3.19.1\n"}, want: Alpine},
		"made from one": {answer: rule{stdout: "file=alpine-release\nID=postmarketos\nID_LIKE=\"alpine\"\n"}, want: Alpine},
		"debian":        {answer: rule{stdout: "file=debian_version\nPRETTY_NAME=\"Debian GNU/Linux 12\"\nID=debian\n"}, want: Debian},
		"ubuntu":        {answer: rule{stdout: "file=debian_version\nID=ubuntu\nID_LIKE=debian\n"}, want: Ubuntu},
		"mint":          {answer: rule{stdout: "ID=linuxmint\nID_LIKE=\"ubuntu debian\"\n"}, want: Mint},
		"kali":          {answer: rule{stdout: "ID=kali\nID_LIKE=debian\n"}, want: Kali},
		"rhel":          {answer: rule{stdout: "file=redhat-release\nID=\"rhel\"\nID_LIKE=\"fedora\"\n"}, want: RedHat},
		"centos":        {answer: rule{stdout: "ID=\"centos\"\nID_LIKE=\"rhel fedora\"\n"}, want: CentOS},
		"rocky":         {answer: rule{stdout: "ID=\"rocky\"\nID_LIKE=\"rhel centos fedora\"\n"}, want: Rocky},
		"alma":          {answer: rule{stdout: "ID=\"almalinux\"\nID_LIKE=\"rhel centos fedora\"\n"}, want: Alma},
		"fedora":        {answer: rule{stdout: "file=redhat-release\nID=fedora\n"}, want: Fedora},
		"oracle":        {answer: rule{stdout: "file=redhat-release\nID=\"ol\"\nID_LIKE=\"fedora\"\n"}, want: RedHat},
		"rhel 6":        {answer: rule{stdout: "file=redhat-release\n"}, want: RedHat},
		"amazon":        {answer: rule{stdout: "ID=\"amzn\"\nID_LIKE=\"fedora\"\n"}, want: Amazon},
		"leap":          {answer: rule{stdout: "ID=\"opensuse-leap\"\nID_LIKE=\"suse opensuse\"\n"}, want: SUSE},
		"sles":          {answer: rule{stdout: "ID=\"sles\"\nID_LIKE=\"suse\"\n"}, want: SUSE},
		"old suse":      {answer: rule{stdout: "file=SuSE-release\n"}, want: SUSE},
		"arch":          {answer: rule{stdout: "file=arch-release\nID=arch\n"}, want: Arch},
		"manjaro":       {answer: rule{stdout: "file=arch-release\nID=manjaro\nID_LIKE=arch\n"}, want: Arch},
		"gentoo":        {answer: rule{stdout: "file=gentoo-release\nID=gentoo\n"}, want: Gentoo},
		"funtoo":        {answer: rule{stdout: "file=gentoo-release\nID=\"funtoo\"\nID_LIKE=\"gentoo\"\n"}, want: Linux},
		"debian's mint": {answer: rule{stdout: "file=debian_version\nID=linuxmint\nID_LIKE=debian\n"}, want: Debian},
		"void":          {answer: rule{stdout: "ID=\"void\"\n"}, want: Linux},
		"alt":           {answer: rule{stdout: "file=altlinux-release\nfile=redhat-release\nID=altlinux\n"}, want: Alt},
		"old alt":       {answer: rule{stdout: "file=altlinux-release\nfile=redhat-release\n"}, want: Alt},
		"flatcar":       {answer: rule{stdout: "ID=flatcar\nID_LIKE=coreos\n"}, want: CoreOS},
		"nixos":         {answer: rule{stdout: "file=nixos-version\nID=nixos\n"}, want: NixOS},
		"openwrt":       {answer: rule{stdout: "file=openwrt_release\nID=\"openwrt\"\nID_LIKE=\"lede openwrt\"\n"}, want: OpenWrt},
		"slackware":     {answer: rule{stdout: "file=slackware-version\n"}, want: Slackware},
		"tinycore":      {answer: rule{stdout: "NAME=TinyCore\nID=tinycore\n"}, want: TinyCore},
		"freebsd":       {answer: rule{stdout: "system=FreeBSD\nkernel=14.0-RELEASE\n"}, want: FreeBSD},
		"dragonfly":     {answer: rule{stdout: "system=DragonFly\nkernel=6.4-RELEASE\n"}, want: DragonFly},
		"openbsd":       {answer: rule{stdout: "system=OpenBSD\nkernel=7.4\n"}, want: OpenBSD},
		"netbsd":        {answer: rule{stdout: "system=NetBSD\nkernel=9.3\n"}, want: NetBSD},
		"another bsd":   {answer: rule{stdout: "system=MidnightBSD\nkernel=3.1\n"}, want: BSD},
		"macos":         {answer: rule{stdout: "system=Darwin\nkernel=23.0.0\n"}, want: Darwin},
		"haiku":         {answer: rule{stdout: "system=Haiku\nkernel=1\n"}, want: Haiku},
		"esxi":          {answer: rule{stdout: "system=VMkernel\nkernel=7.0.3\n"}, want: ESXi},
		"solaris 10":    {answer: rule{stdout: "system=SunOS\nkernel=5.10\nrelease=   Oracle Solaris 10 1/13\n"}, want: Solaris},
		"solaris 11":    {answer: rule{stdout: "system=SunOS\nkernel=5.11\nrelease=   Oracle Solaris 11.4 X86\n"}, want: Solaris11},
		"openindiana":   {answer: rule{stdout: "system=SunOS\nkernel=5.11\nrelease=  OpenIndiana Hipster 2025.10\n"}, want: Solaris11},
		"omnios":        {answer: rule{stdout: "system=SunOS\nkernel=5.11\nrelease=  OmniOS v11 r151046\n"}, want: OmniOS},
		"smartos":       {answer: rule{stdout: "system=SunOS\nkernel=5.11\nrelease=   SmartOS x86_64\n"}, want: SmartOS},
		"minix":         {answer: rule{stdout: "system=Minix\nkernel=3.4.0\n"}, wantErr: ErrNotDetected},
		"nothing":       {want: Linux},
		"not linux":     {answer: rule{status: 1}, wantErr: ErrNotDetected},
		"no connection": {answer: rule{err: lost}, wantErr: lost},
	} {
		t.Run(name, func(t *testing.T) {
			c := machine(t, test.answer)
			g, err := Detect(t.Context(), c, "")
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("error %v, want %v", err, test.wantErr)
			}
			if test.wantErr == nil && g.Name() != test.want {
				t.Errorf("guest %q, want %q", g.Name(), test.want)
			}
			c.expect(probe)
		})
	}
}

func TestHalt(t *testing.T) {
	const systemdTest = "test -d /run/systemd/system"
	for name, test := range map[string]struct {
		guest   string
		rules   []rule
		wantErr error
		asked   []string
	}{
		"alpine":  {guest: Alpine, asked: []string{"sudo: poweroff"}},
		"systemd": {guest: Linux, asked: []string{systemdTest, "sudo: systemctl poweroff"}},
		"fedora":  {guest: Fedora, asked: []string{systemdTest, "sudo: systemctl poweroff"}},
		"other init": {guest: Debian, rules: []rule{{when: "/run/systemd", status: 1}},
			asked: []string{systemdTest, "sudo: shutdown -h now"}},
		"the connection drops": {guest: Alpine, rules: []rule{{when: "poweroff", err: ssh.ErrDisconnected}},
			asked: []string{"sudo: poweroff"}},
		"the shell is killed": {guest: Alpine,
			rules: []rule{{when: "poweroff", err: ssh.ErrNoExitStatus.With("signal", "")}}, asked: []string{"sudo: poweroff"}},
		"refused": {guest: Alpine, rules: []rule{{when: "poweroff", status: 1}}, wantErr: ErrCommand,
			asked: []string{"sudo: poweroff"}},
		"not reachable": {guest: Alpine, rules: []rule{{when: "poweroff", err: ssh.ErrAuthentication}},
			wantErr: ssh.ErrAuthentication, asked: []string{"sudo: poweroff"}},
	} {
		t.Run(name, func(t *testing.T) {
			c := machine(t, test.rules...)
			if err := named(t, test.guest).Halt(t.Context(), c); !errors.Is(err, test.wantErr) {
				t.Errorf("error %v, want %v", err, test.wantErr)
			}
			c.expect(test.asked...)
		})
	}
}

func TestBadPublicKey(t *testing.T) {
	g := named(t, Linux)
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIN1YdxBpNlzxDqfJyw/QKow1F+wvG9hXGoqiysfJOn5Y"
	for _, bad := range []string{"", "hello", key + "\n" + key, "'; rm -rf / #"} {
		c := machine(t)
		for _, change := range []func(context.Context, core.Communicator, string) error{g.InsertPublicKey, g.RemovePublicKey} {
			if err := change(t.Context(), c, bad); !errors.Is(err, ErrPublicKey) {
				t.Errorf("%s: %v", fmt.Sprintf("%q", bad), err)
			}
		}
		c.expect()
	}
}

// words splits a command line as a POSIX shell does, for lines that use no more
// than blanks, single quotes and backslashes.
func words(t *testing.T, line string) []string {
	t.Helper()
	var (
		out    []string
		word   strings.Builder
		open   bool // a word has started
		quoted bool
		escape bool
	)
	for _, r := range line {
		switch {
		case escape:
			word.WriteRune(r)
			escape = false
		case quoted && r != '\'':
			word.WriteRune(r)
		case r == '\'':
			quoted, open = !quoted, true
		case r == '\\':
			escape, open = true, true
		case r == ' ':
			if open {
				out = append(out, word.String())
				word.Reset()
				open = false
			}
		default:
			word.WriteRune(r)
			open = true
		}
	}
	if quoted || escape {
		t.Fatalf("unfinished quoting in %s", line)
	}
	if open {
		out = append(out, word.String())
	}
	return out
}

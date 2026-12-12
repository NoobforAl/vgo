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
	for _, unknown := range []string{"windows", "freebsd", "openbsd", "darwin", "gentoo", "nixos", "opensuse", "Alpine", " "} {
		if _, err := Detect(t.Context(), machine(t), unknown); !errors.Is(err, ErrExplicitNotDetected) {
			t.Errorf("%q: %v", unknown, err)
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
		"mint":          {answer: rule{stdout: "ID=linuxmint\nID_LIKE=\"ubuntu debian\"\n"}, want: Ubuntu},
		"kali":          {answer: rule{stdout: "ID=kali\nID_LIKE=debian\n"}, want: Debian},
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
		"gentoo":        {answer: rule{stdout: "ID=gentoo\n"}, want: Linux},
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
	const systemdTest = "sudo: ps -o comm= 1 | grep -q systemd"
	for name, test := range map[string]struct {
		guest   string
		rules   []rule
		wantErr error
		asked   []string
	}{
		"alpine":  {guest: Alpine, asked: []string{"sudo: poweroff"}},
		"systemd": {guest: Linux, asked: []string{systemdTest, "sudo: systemctl poweroff"}},
		"fedora":  {guest: Fedora, asked: []string{systemdTest, "sudo: systemctl poweroff"}},
		"other init": {guest: Debian, rules: []rule{{when: "ps -o", status: 1}},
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

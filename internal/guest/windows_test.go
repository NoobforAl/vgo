package guest

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/communicator/winrm"
	"github.com/NoobforAl/vgo/internal/core"
)

// answer is what the scripted machine says to a command that holds "on".
type answer struct {
	on     string
	status int
	stdout string
	stderr string
	err    error
	times  int // how often; 0 is every time
}

// shell is a Windows machine that answers from a script.
type shell struct {
	mu       sync.Mutex
	answers  []*answer
	ran      []string
	elevated int
	closed   int
}

func (s *shell) PowerShell()                                    {}
func (s *shell) Ready(context.Context) (bool, error)            { return true, nil }
func (s *shell) WaitReady(context.Context) error                { return nil }
func (s *shell) Upload(context.Context, string, string) error   { return nil }
func (s *shell) Download(context.Context, string, string) error { return nil }
func (s *shell) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed++
	return nil
}

func (s *shell) Execute(_ context.Context, c core.GuestCommand) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ran = append(s.ran, c.Line)
	if c.Sudo {
		s.elevated++
	}
	for i, a := range s.answers {
		if !strings.Contains(c.Line, a.on) {
			continue
		}
		if a.times == 1 {
			s.answers = append(s.answers[:i], s.answers[i+1:]...)
		} else if a.times > 1 {
			a.times--
		}
		if c.Stdout != nil {
			_, _ = io.WriteString(c.Stdout, a.stdout)
		}
		if c.Stderr != nil {
			_, _ = io.WriteString(c.Stderr, a.stderr)
		}
		return a.status, a.err
	}
	return 0, nil
}

func (s *shell) count(text string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, line := range s.ran {
		if strings.Contains(line, text) {
			n++
		}
	}
	return n
}

// restarts answers as a machine does that goes down and comes back.
func restarts(extra ...*answer) *shell {
	return &shell{answers: append(extra,
		&answer{on: "LastBootUpTime", stdout: "20260101\r\n", times: 1},
		&answer{on: "LastBootUpTime", stdout: "20260101\r\n", times: 1}, // still the old one
		&answer{on: "LastBootUpTime", err: winrm.ErrConnect, times: 2},
		&answer{on: "LastBootUpTime", stdout: "20260102\r\n"},
	)}
}

func quick() windows {
	return windows{rebootPoll: time.Millisecond, rebootProbe: time.Second, rebootTimeout: 5 * time.Second}
}

func TestDetectWindows(t *testing.T) {
	for _, configured := range []string{"", "windows", ":windows"} {
		s := &shell{}
		g, err := Detect(t.Context(), s, configured)
		if err != nil || g.Name() != Windows {
			t.Errorf("%q: %v, %v", configured, g, err)
		}
		if asked := len(s.ran) != 0; asked != (configured == "") {
			t.Errorf("%q: asked the machine %v", configured, s.ran)
		}
	}
	if _, err := Detect(t.Context(), &shell{}, "debian"); !errors.Is(err, ErrNotWindows) {
		t.Errorf("got %v", err)
	}
	if _, err := Detect(t.Context(), &shell{answers: []*answer{{on: "SystemRoot", status: 1}}}, ""); !errors.Is(err, ErrNotDetected) {
		t.Errorf("got %v", err)
	}
}

func TestWindowsHalt(t *testing.T) {
	s := &shell{answers: []*answer{{on: "/s /t 1", err: winrm.ErrDisconnected}}}
	if err := newWindows().Halt(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if len(s.ran) != 2 || !strings.HasPrefix(s.ran[0], "shutdown.exe /a") || !strings.Contains(s.ran[1], "/f /d p:4:1") {
		t.Errorf("ran %q", s.ran)
	}
	s = &shell{answers: []*answer{{on: "/s /t 1", status: 5, stderr: "Access is denied."}}}
	if err := newWindows().Halt(t.Context(), s); !errors.Is(err, ErrCommand) || !strings.Contains(err.Error(), "denied") {
		t.Errorf("got %v", err)
	}
}

func TestWindowsReboot(t *testing.T) {
	s := restarts()
	if err := quick().Reboot(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if s.count("shutdown.exe /r") != 1 || s.count("LastBootUpTime") != 5 || s.closed != 2 {
		t.Errorf("ran %q, closed %d", s.ran, s.closed)
	}
}

func TestWindowsRebootThatDoesNotHappen(t *testing.T) {
	g := quick()
	g.rebootTimeout = 30 * time.Millisecond
	s := &shell{answers: []*answer{{on: "LastBootUpTime", stdout: "20260101"}}}
	if err := g.Reboot(t.Context(), s); !errors.Is(err, ErrRebootTimeout) {
		t.Errorf("got %v", err)
	}
}

func TestWindowsHostname(t *testing.T) {
	set := func(s *shell, name string) error {
		return quick().SetHostname(t.Context(), s, name)
	}
	// The name it has already: nothing restarts.
	s := &shell{}
	if err := set(s, "web"); err != nil || len(s.ran) != 1 || !strings.HasPrefix(s.ran[0], "$name = 'web'\n") {
		t.Errorf("%v, ran %q", err, s.ran)
	}
	s = restarts(&answer{on: "Rename(", status: renamed})
	if err := set(s, "web"); err != nil || s.count("shutdown.exe /r") != 1 {
		t.Errorf("%v, ran %q", err, s.ran)
	}
	s = &shell{answers: []*answer{{on: "Rename(", status: 1, stderr: "Windows refused the name with the code 5"}}}
	if err := set(s, "web"); !errors.Is(err, ErrCommand) || !strings.Contains(err.Error(), "code 5") {
		t.Errorf("got %v", err)
	}
	for _, name := range []string{"web.example.com", "-a", "a-", "12345", "a_b", strings.Repeat("a", 64)} {
		s := &shell{}
		if err := set(s, name); !errors.Is(err, ErrHostname) || len(s.ran) != 0 {
			t.Errorf("%q: %v, ran %q", name, err, s.ran)
		}
	}
}

func TestWindowsSharedFolder(t *testing.T) {
	s := &shell{}
	err := windows{}.MountSharedFolder(t.Context(), s, core.SharedMount{Name: "vagrant", GuestPath: "/vagrant"})
	if err != nil || len(s.ran) != 1 || s.elevated != 0 ||
		!strings.HasPrefix(s.ran[0], "$point = '/vagrant'\n$name = 'vagrant'\n") ||
		!strings.Contains(s.ran[0], `mklink /D "$MountPoint" "$Unc"`) {
		t.Errorf("%v, ran %q", err, s.ran)
	}
	for name, m := range map[string]core.SharedMount{
		"owner":          {Name: "a", GuestPath: "/a", Owner: "me"},
		"options":        {Name: "a", GuestPath: "/a", Options: []string{"ro"}},
		"name of a path": {Name: `a\b`, GuestPath: "/a"},
		"command":        {Name: "a&calc", GuestPath: "/a"},
		"path":           {Name: "a", GuestPath: `C:\a" & calc "`},
		"variable":       {Name: "a", GuestPath: `C:\%TEMP%`},
	} {
		s := &shell{}
		if err := (windows{}).MountSharedFolder(t.Context(), s, m); !errors.Is(err, ErrSharedFolder) || len(s.ran) != 0 {
			t.Errorf("%s: %v, ran %q", name, err, s.ran)
		}
	}
	failing := &shell{answers: []*answer{{on: "mklink", status: 1, stderr: "cannot be reached"}}}
	err = windows{}.MountSharedFolder(t.Context(), failing, core.SharedMount{Name: "a", GuestPath: "/a"})
	if !errors.Is(err, ErrCommand) || !strings.Contains(err.Error(), "cannot be reached") {
		t.Errorf("got %v", err)
	}
}

func TestWindowsHasNoKeyLogin(t *testing.T) {
	var g core.Guest = newWindows()
	for _, err := range []error{
		g.InsertPublicKey(t.Context(), &shell{}, "k"), g.RemovePublicKey(t.Context(), &shell{}, "k"),
	} {
		if !errors.Is(err, ErrWindowsUnsupported) {
			t.Errorf("got %v", err)
		}
	}
	if _, ok := g.(core.NetworkConfigurer); ok {
		t.Error("says it sets up networks")
	}
	if _, ok := g.(core.RsyncPreparer); ok {
		t.Error("says it takes rsync")
	}
}

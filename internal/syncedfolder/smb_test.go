package syncedfolder

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/ui"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

// fakeWindows answers the script of the shares as Windows does.
type fakeWindows struct {
	t        *testing.T
	shares   []hostShare
	users    map[string]string // by share
	password string            // the only good one
	fail     string
	seen     []string // the arguments of every run
}

func (w *fakeWindows) answer(c process.Command) (process.Result, error) {
	w.seen = append(w.seen, strings.Join(c.Args, " "))
	raw, err := io.ReadAll(c.Stdin)
	if err != nil {
		w.t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(string(raw))
	if err != nil {
		w.t.Fatal(err)
	}
	var in struct {
		Action, Mark, User, Password string
		Remove                       []string
		Create                       []newShare
	}
	if err := json.Unmarshal(data, &in); err != nil {
		w.t.Fatal(err)
	}
	reply := func(tag string, v any) (process.Result, error) {
		out, err := json.Marshal(v)
		return process.Result{Stdout: []byte(tag + base64.StdEncoding.EncodeToString(out) + "\r\n")}, err
	}
	drop := func(name string) {
		w.shares = slices.DeleteFunc(w.shares, func(s hostShare) bool { return s.Name == name && s.Description == in.Mark })
	}
	switch in.Action {
	case "validate":
		return reply(resultTag, map[string]bool{"valid": in.Password == w.password})
	case "list":
		return reply(resultTag, map[string]any{"shares": w.shares})
	}
	if w.fail != "" {
		return reply(errorTag, map[string]string{"message": w.fail})
	}
	for _, name := range in.Remove {
		drop(name)
	}
	for _, s := range in.Create {
		drop(s.Name)
		w.shares = append(w.shares, hostShare{Name: s.Name, Path: s.Path, Description: in.Mark})
		w.users[s.Name] = s.User
	}
	return reply(resultTag, struct{}{})
}

// identified is a machine that has an ID.
type identified struct {
	core.MachineContext
	ui ui.UI
}

func (identified) ID() string { return "id-1" }

func (m identified) UI() ui.UI { return m.ui }

func smbSetup(t *testing.T, admin bool, lines ...string) (*manager, identified, *fakeWindows, *harness.Harness, *uitest.Recorder) {
	t.Helper()
	programs := &remote.Programs{}
	h, inner, o := setup(t, programs, "fake", append(lines, `config.vm.synced_folder ".", "/vagrant", disabled: true`)...)
	o.Platform.OS = "windows"
	o.Platform.IsAdmin = func() (bool, error) { return admin, nil }
	w := &fakeWindows{t: t, users: map[string]string{}, password: "right pass"}
	programs.Answer = w.answer
	s := newManager(o)
	s.addresses = func() ([]string, error) { return []string{"10.0.0.1", "10.0.0.2"}, nil }
	said := &uitest.Recorder{}
	return s, identified{inner, said}, w, h, said
}

const smbFolder = `config.vm.synced_folder "src", "/data", type: "smb", smb_username: "me@office", smb_password: "right pass"`

func TestSMBSharesMountsAndCleansUp(t *testing.T) {
	s, m, w, h, _ := smbSetup(t, true, smbFolder+`, mount_options: ["vers=2.1,ro"], owner: "www"`)
	w.shares = []hostShare{{Name: "C$", Path: `C:\`, Description: "Default share"}}
	if err := s.Check(m); err != nil {
		t.Fatal(err)
	}
	if err := s.Prepare(t.Context(), m, nil); err != nil {
		t.Fatal(err)
	}
	if len(w.shares) != 2 || w.shares[1].Path != followed(t, h.Root, "src") || w.users[w.shares[1].Name] != "me@office" {
		t.Fatalf("shares %+v, users %v", w.shares, w.users)
	}
	record, err := m.Data().ReadFile(smbRecord)
	if err != nil || strings.Contains(string(record), "right pass") || strings.Contains(string(record), "office") {
		t.Errorf("record %s, %v", record, err)
	}

	g := &mounter{reachable: "10.0.0.2"}
	if err := s.Enable(t.Context(), core.FolderTarget{Machine: m, Communicator: &remote.Communicator{}, Guest: g}); err != nil {
		t.Fatal(err)
	}
	if len(g.smb) != 1 {
		t.Fatalf("mounted %+v", g.smb)
	}
	got := g.smb[0]
	if got.Host != "10.0.0.2" || got.Share != w.shares[1].Name || got.Username != "me" || got.Domain != "office" ||
		got.Owner != "www" || g.passwords[0] != "right pass" || !slices.Equal(got.Options, []string{"mfsymlinks", "vers=2.1", "ro"}) {
		t.Errorf("mounted %+v with %q", got, g.passwords)
	}
	g.reachable = ""
	err = s.Enable(t.Context(), core.FolderTarget{Machine: m, Communicator: &remote.Communicator{}, Guest: g})
	if !errors.Is(err, ErrSMBNoHost) {
		t.Errorf("no address answers: %v", err)
	}

	if err := s.Cleanup(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if len(w.shares) != 1 || w.shares[0].Name != "C$" {
		t.Errorf("left %+v", w.shares)
	}
	for _, args := range w.seen {
		if strings.Contains(args, "right pass") || strings.Contains(args, encodeCommand("right pass")) {
			t.Error("the password is on a command line")
		}
	}
}

func TestSMBNeedsAnAdministrator(t *testing.T) {
	s, m, w, _, _ := smbSetup(t, false, smbFolder)
	if err := s.Check(m); !errors.Is(err, ErrSMBAdmin) {
		t.Errorf("first: %v", err)
	}
	// Once an administrator has made them, vgo does not need the rights to use
	// them, but to remove them.
	s.Platform.IsAdmin = func() (bool, error) { return true, nil }
	if err := s.Prepare(t.Context(), m, nil); err != nil {
		t.Fatal(err)
	}
	s.Platform.IsAdmin = func() (bool, error) { return false, nil }
	if err := errors.Join(s.Check(m), s.Prepare(t.Context(), m, nil)); err != nil {
		t.Errorf("the shares are there: %v", err)
	}
	if err := s.Cleanup(t.Context(), m); !errors.Is(err, ErrSMBAdmin) || len(w.shares) != 1 {
		t.Errorf("cleanup: %v, %+v", err, w.shares)
	}
	if recorded, err := recordedShares(m); err != nil || len(recorded) != 1 {
		t.Errorf("forgotten: %+v, %v", recorded, err)
	}
}

// A share of somebody else is used when it is the same directory, and is never
// changed or removed.
func TestSMBSharesOfOthers(t *testing.T) {
	s, m, w, h, _ := smbSetup(t, true, smbFolder+`, smb_id: "Team"`)
	w.shares = []hostShare{{Name: "team", Path: followed(t, h.Root, "src")}}
	if err := errors.Join(s.Prepare(t.Context(), m, nil), s.Cleanup(t.Context(), m)); err != nil || len(w.shares) != 1 {
		t.Errorf("same directory: %v, %+v", err, w.shares)
	}
	w.shares[0].Path = h.Root
	if err := s.Prepare(t.Context(), m, nil); !errors.Is(err, ErrSMBName) || w.shares[0].Path != h.Root {
		t.Errorf("another directory: %v, %+v", err, w.shares)
	}
}

func TestSMBRemovesWhatIsNoLongerUsed(t *testing.T) {
	s, m, w, _, _ := smbSetup(t, true, smbFolder)
	mark := s.mark(m)
	w.shares = []hostShare{{Name: "old", Path: "x", Description: mark}, {Name: "taken", Path: "y", Description: "theirs"}}
	if err := recordShares(m, []hostShare{{Name: "old", Path: "x"}, {Name: "taken", Path: "z"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Prepare(t.Context(), m, nil); err != nil {
		t.Fatal(err)
	}
	if len(w.shares) != 2 || w.shares[0].Name != "taken" {
		t.Errorf("shares %+v", w.shares)
	}
}

func TestSMBKeepsTheRecordWhenItFails(t *testing.T) {
	s, m, w, _, _ := smbSetup(t, true, smbFolder)
	w.fail = "Access is denied."
	err := s.Prepare(t.Context(), m, nil)
	if !errors.Is(err, ErrSMBShare) || !strings.Contains(err.Error(), w.fail) {
		t.Errorf("Prepare: %v", err)
	}
	if recorded, err := recordedShares(m); err != nil || len(recorded) != 1 {
		t.Errorf("recorded %+v, %v", recorded, err)
	}
}

func TestSMBAsksForCredentials(t *testing.T) {
	s, m, w, h, said := smbSetup(t, true, `config.vm.synced_folder "src", "/data", type: "smb"`)
	said.Answers = []string{"me", "wrong pass", "", "right pass"}
	if err := s.Prepare(t.Context(), m, nil); err != nil {
		t.Fatal(err)
	}
	if len(w.users) != 1 || w.users[w.shares[0].Name] != "me" {
		t.Errorf("users %v", w.users)
	}
	if got := h.Scrubber.Scrub("x right pass y"); strings.Contains(got, "right pass") {
		t.Errorf("the log would show %q", got)
	}
	// Asked once for a machine.
	g := &mounter{reachable: "10.0.0.1"}
	if err := s.Enable(t.Context(), core.FolderTarget{Machine: m, Communicator: &remote.Communicator{}, Guest: g}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(g.passwords, []string{"right pass"}) || strings.Contains(said.Text(), "right pass") {
		t.Errorf("passwords %q", g.passwords)
	}
	err := filepath.WalkDir(h.Root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if strings.Contains(string(data), "right pass") {
			t.Errorf("%s holds the password", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSMBGivesUpAsking(t *testing.T) {
	s, m, _, _, said := smbSetup(t, true, `config.vm.synced_folder "src", "/data", type: "smb"`)
	for range credentialTries {
		said.Answers = append(said.Answers, "me", "wrong pass")
	}
	if err := s.Prepare(t.Context(), m, nil); !errors.Is(err, ErrSMBWrongCredentials) {
		t.Errorf("Prepare: %v", err)
	}
}

type mute struct{ ui.UI }

func (mute) Interactive() bool { return false }

func TestSMBRefuses(t *testing.T) {
	for name, tt := range map[string]struct {
		line, os string
		want     error
	}{
		"linux host":     {smbFolder, linux, ErrSMBNotSupported},
		"turned off":     {smbFolder + "\n  config.smb.functional = false", "", ErrSMBNotSupported},
		"no credentials": {`config.vm.synced_folder "src", "/data", type: "smb"`, "", ErrSMBCredentials},
		"share name":     {smbFolder + `, smb_id: "a/b"`, "", ErrInvalid},
		"address":        {smbFolder + `, smb_host: "10.0.0.1/c$"`, "", ErrInvalid},
		"password lines": {`config.vm.synced_folder "src", "/data", type: "smb", smb_username: "a", smb_password: "x\ndomain=y"`, "", ErrInvalid},
		"one id twice": {smbFolder + `, smb_id: "a"` + "\n  config.vm.synced_folder \"src\", \"/b\", type: \"smb\", smb_id: \"A\"",
			"", ErrInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			s, m, _, _, said := smbSetup(t, true, tt.line)
			if tt.os != "" {
				s.Platform.OS = tt.os
			}
			m.ui = mute{said}
			if err := s.Check(m); !errors.Is(err, tt.want) {
				t.Errorf("Check: %v, want %v", err, tt.want)
			}
		})
	}
}

func TestMergeOptions(t *testing.T) {
	got := mergeOptions([]string{"vers=3.0", "mfsymlinks"}, []string{"vers=2.1,ro", "uid=5"})
	if !slices.Equal(got, []string{"mfsymlinks", "vers=2.1", "ro", "uid=5"}) {
		t.Errorf("merged %q", got)
	}
}

func TestSplitUser(t *testing.T) {
	for name, want := range map[string][2]string{"me": {"me", ""}, "me@dom": {"me", "dom"}, `dom\me`: {"me", "dom"}} {
		if user, domain := splitUser(name); user != want[0] || domain != want[1] {
			t.Errorf("%s: %q, %q", name, user, domain)
		}
	}
}

func TestDarwinShares(t *testing.T) {
	listed := "List of Share Points\nname:\t\tvgo-1\npath:\t\t/Users/me/a: b\n\tsmb:\t{\n\t\tname:\t\tvgo-1\n\t\tshared:\t1\n\t}\n"
	p := &remote.Programs{Answer: func(c process.Command) (process.Result, error) {
		switch {
		case slices.Contains(c.Args, "-l"):
			return process.Result{Stdout: []byte(listed)}, nil
		case slices.Contains(c.Args, "gethashtypes"):
			return process.Result{Stdout: []byte("SALTED-SHA512-PBKDF2\nSMB-NT\n")}, nil
		}
		return process.Result{}, nil
	}}
	d := darwinShares{runner: p}
	got, err := d.list(t.Context())
	if err != nil || !slices.Equal(got, []hostShare{{Name: "vgo-1", Path: "/Users/me/a: b"}}) {
		t.Fatalf("list %+v, %v", got, err)
	}
	if err := d.change(t.Context(), "", []string{"gone"}, []newShare{{Name: "vgo-1", Path: "/x", User: "me"}}); err != nil {
		t.Fatal(err)
	}
	var ran []string
	for _, c := range p.Runs() {
		if c.Path == "/usr/bin/sudo" {
			ran = append(ran, strings.Join(c.Args, " "))
		}
	}
	want := []string{sharing + " -l", sharing + " -l", sharing + " -r vgo-1", sharing + " -a /x -S vgo-1 -s 001 -g 000 -n vgo-1"}
	if !slices.Equal(ran, want) {
		t.Errorf("ran\n%s", strings.Join(ran, "\n"))
	}
}

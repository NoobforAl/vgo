package syncedfolder

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

// split reads the -e option as rsync does (do_cmd in its main.c).
func split(cmd string) []string {
	var out []string
	for i := 0; i < len(cmd); i++ {
		if cmd[i] == ' ' {
			continue
		}
		var word strings.Builder
		quoted := byte(0)
		for ; i < len(cmd) && (cmd[i] != ' ' || quoted != 0); i++ {
			if c := cmd[i]; c == '\'' || c == '"' {
				if quoted == 0 {
					quoted = c
					continue
				}
				if c == quoted {
					if i+1 == len(cmd) || cmd[i+1] != quoted {
						quoted = 0
						continue
					}
					i++ // a doubled quote is the quote
				}
			}
			word.WriteByte(cmd[i])
		}
		out = append(out, word.String())
	}
	return out
}

func TestRsyncWordKeepsOneWord(t *testing.T) {
	values := []string{"plain", "with space", `it's`, `say "hi"`, `a'b"c d`, "", "-o ProxyCommand=x; rm -rf /", "''"}
	words := make([]string, len(values))
	for i, v := range values {
		words[i] = rsyncWord(v)
	}
	if got := split(strings.Join(words, " ")); !slices.Equal(got, values) {
		t.Errorf("rsync would read %q, want %q", got, values)
	}
}

// shellWords is what a POSIX shell makes of line.
func shellWords(t *testing.T, line string) []string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("there is no sh to ask")
	}
	out, err := exec.Command(sh, "-c", `for a in `+line+`; do printf '%s\0' "$a"; done`).Output()
	if err != nil {
		t.Fatalf("sh cannot read %s: %v", line, err)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
}

func target(t *testing.T, m core.MachineContext, c *remote.Communicator) core.FolderTarget {
	t.Helper()
	return core.FolderTarget{
		Machine: m, Communicator: c, Guest: &remote.Guest{},
		SSH: &core.SSHInfo{Host: "127.0.0.1", Port: 2222, Username: "vagrant", PrivateKeyPaths: []string{"/k/a key%1", "/k/b"}},
	}
}

func after(args []string, option string) string {
	if i := slices.Index(args, option); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func TestSync(t *testing.T) {
	programs := &remote.Programs{}
	h, m, o := setup(t, programs, "virtualbox")
	o.Platform.OS = "linux"
	c := &remote.Communicator{}
	hostile := `/srv/a'; touch /pwned; '$(id)`
	folder := RsyncFolder{
		ID: "x", HostPath: h.Root, GuestPath: hostile, Chown: true, Owner: "o'wner $x",
		Exclude: []string{"*.log", "/deep/er"},
	}
	if err := NewRsync(o).Sync(context.Background(), target(t, m, c), folder); err != nil {
		t.Fatal(err)
	}
	runs := programs.Runs()
	if len(runs) != 1 || runs[0].Path != "/bin/rsync" || runs[0].Dir != h.Root || !runs[0].Shield {
		t.Fatalf("runs: %+v", runs)
	}
	args := runs[0].Args
	source := strings.TrimSuffix(h.Root, "/") + "/"
	prefix := []string{"--verbose", "--archive", "--delete", "-z", "--copy-links", "--no-owner", "--no-group",
		"--rsync-path", "sudo rsync", "--protect-args", "-e"}
	if !slices.Equal(args[:len(prefix)], prefix) {
		t.Errorf("arguments: %q", args)
	}
	// With --protect-args the path goes to the other rsync as it is.
	if got, want := args[len(args)-2:], []string{source, "vagrant@127.0.0.1:" + hostile}; !slices.Equal(got, want) {
		t.Errorf("source and destination: %q, want %q", got, want)
	}
	// The directory of vgo holds the private keys.
	for _, e := range []string{".vgo/", ".vagrant/", "*.log", "/deep/er"} {
		if i := slices.Index(args, e); i < 1 || args[i-1] != "--exclude" {
			t.Errorf("%s is not excluded: %q", e, args)
		}
	}
	want := []string{"ssh", "-p", "2222", "-o", "LogLevel=FATAL", "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null", "-o", `IdentityFile="/k/a key%%1"`, "-i", "/k/b"}
	if got := split(after(args, "-e")); !slices.Equal(got, want) {
		t.Errorf("ssh command: %q, want %q", got, want)
	}

	events := c.Events()
	if len(events) != 2 || events[0] != "prepare-rsync "+hostile || !strings.HasPrefix(events[1], "sudo find ") {
		t.Fatalf("events: %q", events)
	}
	words := shellWords(t, strings.TrimPrefix(events[1], "sudo "))
	wantWords := []string{"find", hostile,
		"-path", hostile + "/*.log", "-prune", "-o", "-path", hostile + "/deep/er", "-prune", "-o",
		"!", "-type", "l", "-a", "(", "!", "-user", "o'wner $x", "-o", "!", "-group", "vagrant", ")",
		"-exec", "chown", "o'wner $x:vagrant", "{}", "+"}
	if !slices.Equal(words, wantWords) {
		t.Errorf("the guest would read\n%q\nwant\n%q", words, wantWords)
	}
}

// appliance is a guest without sudo.
type appliance struct {
	remote.Guest

	owner core.Communicator
}

func (*appliance) RsyncCommand() string                             { return "rsync -zz" }
func (a *appliance) RsyncOwner(core.Communicator) core.Communicator { return a.owner }

func TestSyncWithoutSudo(t *testing.T) {
	programs := &remote.Programs{}
	h, m, o := setup(t, programs, "virtualbox")
	folder := RsyncFolder{ID: "x", HostPath: h.Root, GuestPath: "/srv", Chown: true}
	c, owner := &remote.Communicator{}, &remote.Communicator{}
	to := target(t, m, c)
	for _, guest := range []*appliance{{}, {owner: owner}} {
		to.Guest = guest
		if err := NewRsync(o).Sync(context.Background(), to, folder); err != nil {
			t.Fatal(err)
		}
	}
	for _, run := range programs.Runs() {
		if got := after(run.Args, "--rsync-path"); got != "" && got != "rsync -zz" {
			t.Errorf("rsync in the guest: %q", got)
		}
	}
	for _, event := range c.Events() {
		if strings.Contains(event, "chown") {
			t.Errorf("not by the guest's own way: %q", event)
		}
	}
	if got := owner.Events(); len(got) != 1 || !strings.Contains(got[0], "chown") {
		t.Errorf("owner events: %q", got)
	}
}

func TestSyncVariants(t *testing.T) {
	run := func(t *testing.T, programs *remote.Programs, goos string, f RsyncFolder) ([]process.Command, []string) {
		t.Helper()
		_, m, o := setup(t, programs, "virtualbox")
		o.Platform.OS = goos
		c := &remote.Communicator{Answer: func(command core.GuestCommand) remote.Reply {
			if strings.Contains(command.Line, "--version") {
				return remote.Reply{Stdout: "rsync  version 3.2.7  protocol version 31\n"}
			}
			return remote.Reply{}
		}}
		if f.HostPath == "" {
			f.HostPath = "/p"
		}
		f.ID, f.GuestPath = "x", "/g h"
		if err := NewRsync(o).Sync(context.Background(), target(t, m, c), f); err != nil {
			t.Fatal(err)
		}
		return programs.Runs(), c.Events()
	}

	t.Run("an rsync that cannot keep paths from the shell", func(t *testing.T) {
		runs, _ := run(t, &remote.Programs{Version: "2.6.9"}, "linux", RsyncFolder{})
		args := runs[0].Args
		if slices.Contains(args, "--protect-args") || args[len(args)-1] != "vagrant@127.0.0.1:'/g h'" {
			t.Errorf("%q", args)
		}
	})
	t.Run("own arguments and rsync_path, no chown", func(t *testing.T) {
		runs, events := run(t, &remote.Programs{}, "linux",
			RsyncFolder{Args: []string{"-a", "--owner"}, RsyncPath: "doas rsync"})
		args := runs[0].Args
		if !slices.Equal(args[:5], []string{"-a", "--owner", "--no-group", "--rsync-path", "doas rsync"}) {
			t.Errorf("%q", args)
		}
		if len(events) != 1 {
			t.Errorf("chown ran although it is off: %q", events)
		}
	})
	t.Run("ownership by rsync", func(t *testing.T) {
		runs, events := run(t, &remote.Programs{}, "linux", RsyncFolder{Ownership: true, Chown: true, Group: "g"})
		if !slices.Contains(runs[0].Args, "--chown=vagrant:g") || slices.Contains(runs[0].Args, "--no-owner") {
			t.Errorf("%q", runs[0].Args)
		}
		if slices.ContainsFunc(events, func(e string) bool { return strings.HasPrefix(e, "sudo find") }) {
			t.Errorf("events: %q", events)
		}
	})
	t.Run("windows", func(t *testing.T) {
		programs := &remote.Programs{Missing: []string{"cygpath"}}
		runs, _ := run(t, programs, "windows", RsyncFolder{HostPath: `C:\Users\a b\p`})
		args := runs[0].Args
		if args[len(args)-2] != "/cygdrive/c/Users/a b/p/" || !slices.Contains(args, "--chmod=ugo=rwX") ||
			!slices.Contains(args, "--no-perms") {
			t.Errorf("%q", args)
		}
		if !slices.Equal(runs[0].Env, []string{"CYGWIN=noglob", "MSYS=noglob"}) {
			t.Errorf("environment: %q", runs[0].Env)
		}
	})
	t.Run("windows with cygpath", func(t *testing.T) {
		programs := &remote.Programs{Answer: func(c process.Command) (process.Result, error) {
			if c.Path == "/bin/cygpath" {
				return process.Result{Stdout: []byte("/c/p\n")}, nil
			}
			return process.Result{}, nil
		}}
		runs, _ := run(t, programs, "windows", RsyncFolder{HostPath: `C:\p`})
		if got := runs[1].Args[len(runs[1].Args)-2]; got != "/c/p/" {
			t.Errorf("source %q", got)
		}
	})
}

func TestSyncFails(t *testing.T) {
	ctx := context.Background()
	programs := &remote.Programs{Answer: func(process.Command) (process.Result, error) {
		return process.Result{ExitCode: 12, Stderr: []byte("broken pipe\n")}, nil
	}}
	_, m, o := setup(t, programs, "virtualbox")
	f := RsyncFolder{ID: "x", HostPath: "/p", GuestPath: "/g", Chown: true}
	c := &remote.Communicator{}
	err := NewRsync(o).Sync(ctx, target(t, m, c), f)
	if !errors.Is(err, ErrRsync) || !strings.Contains(err.Error(), "broken pipe") {
		t.Errorf("a failed rsync: %v", err)
	}

	programs.Answer = nil
	c.Answer = func(core.GuestCommand) remote.Reply { return remote.Reply{Status: 1, Stderr: "no such user"} }
	if err := NewRsync(o).Sync(ctx, target(t, m, c), f); !errors.Is(err, ErrRsyncPost) {
		t.Errorf("a failed chown: %v", err)
	}

	bad := target(t, m, c)
	bad.SSH.Username = "-oProxyCommand=calc"
	before := len(programs.Runs())
	if err := NewRsync(o).Sync(ctx, bad, f); !errors.Is(err, ErrInvalid) || len(programs.Runs()) != before {
		t.Errorf("a user name that is an option: %v", err)
	}
	bare := target(t, m, c)
	bare.Guest = remote.BareGuest{}
	if err := NewRsync(o).Sync(ctx, bare, f); !errors.Is(err, ErrGuest) {
		t.Errorf("a guest without rsync: %v", err)
	}
}

func TestRsyncVersion(t *testing.T) {
	for output, want := range map[string]string{
		"rsync  version 3.2.7  protocol version 31\n":                    "3.2.7",
		"rsync version v3.1.0 protocol version 31":                       "3.1.0",
		"openrsync: protocol version 29\nrsync version 2.6.9 compatible": "2.6.9",
		"nothing": "",
	} {
		if got := rsyncVersion(output); got != want {
			t.Errorf("%q: %q, want %q", output, got, want)
		}
	}
}

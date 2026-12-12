package rsyncauto

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/syncedfolder"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

func TestExcludeMatcher(t *testing.T) {
	for _, tt := range []struct {
		pattern, path string
		dir, want     bool
	}{
		{"*.log", "a.log", false, true},
		{"*.log", "deep/a.log", false, true},
		{"*.log", "a.logs", false, false},
		{".git/", ".git", true, true},
		{".git/", ".git", false, false},
		{".git", "sub/.git", true, true},
		{"/build", "build", true, true},
		{"/build", "src/build", true, false},
		{"src/gen", "a/src/gen", false, true},
		{"a/*/c", "a/b/c", false, true},
		{"a/*/c", "a/b/x/c", false, false},
		{"a/**/c", "a/b/x/c", false, true},
		{"file?", "file1", false, true},
		{"file[!0-9]", "filea", false, true},
		{"file[!0-9]", "file1", false, false},
		{"tmp/***", "tmp", true, true},
		{"a+b(c)", "a+b(c)", false, true},
	} {
		m := excludeMatcher(tt.pattern)
		if m == nil {
			t.Errorf("%q: not understood", tt.pattern)
			continue
		}
		if got := m(tt.path, tt.dir); got != tt.want {
			t.Errorf("%q on %q (dir %v): %v", tt.pattern, tt.path, tt.dir, got)
		}
	}
	// What cannot be followed is watched.
	for _, pattern := range []string{"+ keep", "a[", `a\*`, "/"} {
		if excludeMatcher(pattern) != nil {
			t.Errorf("%q was taken to be understood", pattern)
		}
	}
	all := ignored(nil, []string{"*.log"}, []string{"--include=important.log"})
	if all("important.log", false) {
		t.Error("an excluded file that a rule brings back is not watched")
	}
}

const file = `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.synced_folder ".", "/vagrant", disabled: true
  c.vm.synced_folder "src", "/src", type: "rsync", rsync__exclude: "*.log"
end
`

type fixture struct {
	h    *harness.Harness
	comm *remote.Communicator
	runs chan process.Command
}

func booted(t *testing.T, vagrantfile string) *fixture {
	t.Helper()
	f := &fixture{h: harness.New(t, vagrantfile), comm: &remote.Communicator{}, runs: make(chan process.Command, 100)}
	f.h.Write("src/a", "1")
	programs := &remote.Programs{Answer: func(c process.Command) (process.Result, error) {
		f.runs <- c
		return process.Result{}, nil
	}}
	f.h.Runner = programs
	f.h.OK(up.Command(f.h.Registry))
	m, _ := remote.Machine(t, f.h, "fake")
	folders := syncedfolder.New(syncedfolder.Options{Platform: f.h.Platform(), Runner: programs})
	if err := folders.Prepare(context.Background(), m, nil); err != nil {
		t.Fatal(err)
	}
	return f
}

type result struct {
	code int
	err  error
}

// start runs the command; its end arrives on the channel.
func (f *fixture) start(t *testing.T, args ...string) <-chan result {
	t.Helper()
	cmd := command(f.h.Registry, remote.Connect(f.comm), remote.Detect(&remote.Guest{}), 5*time.Millisecond)
	done := make(chan result, 1)
	go func() {
		code, err := f.h.Run(cmd, args...)
		done <- result{code, err}
	}()
	return done
}

func (f *fixture) await(t *testing.T, what string) {
	t.Helper()
	select {
	case <-f.runs:
	case <-time.After(20 * time.Second):
		t.Fatalf("no rsync for %s", what)
	}
	// A file that is seen half written is copied once more.
	for {
		select {
		case <-f.runs:
		case <-time.After(100 * time.Millisecond):
			return
		}
	}
}

// quiet checks that nothing is copied for a while.
func (f *fixture) quiet(t *testing.T, after string) {
	t.Helper()
	select {
	case <-f.runs:
		t.Fatalf("rsync ran after %s", after)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestRsyncAuto(t *testing.T) {
	f := booted(t, file)
	done := f.start(t)
	f.await(t, "the start")
	f.quiet(t, "the start")
	// The first look may still be on its way after the initial copy.
	f.h.Write("src/sub/b", "22")
	f.await(t, "a new file")
	f.h.Write("src/a", "longer")
	f.await(t, "a changed file")
	f.h.Write("src/x.log", "noise")
	f.quiet(t, "an excluded file")

	close(f.h.Interrupt)
	select {
	case r := <-done:
		if r.code != 0 || r.err != nil {
			t.Fatal(r.code, r.err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the command did not end")
	}
	f.h.Expect("Doing an initial rsync...", "Watching: ")
}

func TestRsyncAutoNothingToWatch(t *testing.T) {
	f := booted(t, strings.Replace(file, `rsync__exclude: "*.log"`, `rsync__auto: false`, 1))
	r := <-f.start(t)
	if r.code != 1 || r.err != nil {
		t.Fatal(r.code, r.err)
	}
	f.h.Expect("There are no paths to watch!")
	// The initial copy also takes the folders that are not watched.
	if len(f.runs) != 1 {
		t.Errorf("%d copies", len(f.runs))
	}
}

func TestRsyncAutoFolderTakenOut(t *testing.T) {
	f := booted(t, file)
	f.h.Write("Vagrantfile", strings.Replace(file, `"src", "/src"`, `"other", "/src"`, 1))
	f.h.Write("other/c", "1")
	r := <-f.start(t)
	if r.code != 1 || r.err != nil {
		t.Fatal(r.code, r.err)
	}
	f.h.Expect("Not syncing ")
	if len(f.runs) != 0 {
		t.Error("a folder that was taken out was copied")
	}
}

func TestRsyncAutoFlags(t *testing.T) {
	f := booted(t, file)
	r := <-f.start(t, "--no-poll")
	if !errors.Is(r.err, project.ErrFlagUnsupported) {
		t.Fatal(r.code, r.err)
	}
	close(f.h.Interrupt)
	r = <-f.start(t, "--poll", "--rsync-chown")
	if r.code != 0 || r.err != nil {
		t.Fatal(r.code, r.err)
	}
	if args := (<-f.runs).Args; !slices.Contains(args, "--chown=vagrant:vagrant") {
		t.Errorf("%q", args)
	}
}

package rsync

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/syncedfolder"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

const file = `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.synced_folder ".", "/vagrant", type: "rsync"
end
`

type fixture struct {
	h        *harness.Harness
	programs *remote.Programs
	comm     *remote.Communicator
	guest    *remote.Guest
}

// booted is a running machine whose synced folders were set up.
func booted(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		h: harness.New(t, file), programs: &remote.Programs{},
		comm: &remote.Communicator{}, guest: &remote.Guest{},
	}
	f.h.Runner = f.programs
	f.h.OK(up.Command(f.h.Registry))
	m, _ := remote.Machine(t, f.h, "fake")
	folders := syncedfolder.New(syncedfolder.Options{Platform: f.h.Platform(), Runner: f.programs})
	if err := folders.Prepare(context.Background(), m, nil); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) run(args ...string) (int, error) {
	return f.h.Run(Command(f.h.Registry, remote.Connect(f.comm), remote.Detect(f.guest)), args...)
}

func TestRsync(t *testing.T) {
	f := booted(t)
	if code, err := f.run(); code != 0 || err != nil {
		t.Fatal(code, err)
	}
	f.h.Expect("Rsyncing folder: ")
	runs := f.programs.Runs()
	if len(runs) != 1 || !strings.HasSuffix(runs[0].Args[len(runs[0].Args)-1], "vagrant@127.0.0.1:/vagrant") {
		t.Fatalf("runs: %+v", runs)
	}
	if !slices.Equal(f.guest.Prepared(), []string{"/vagrant"}) {
		t.Errorf("prepared: %v", f.guest.Prepared())
	}
	if events := f.comm.Events(); events[len(events)-1] != "close" {
		t.Errorf("events: %q", events)
	}

	if code, err := f.run("--rsync-chown"); code != 0 || err != nil {
		t.Fatal(code, err)
	}
	// The guest says no version of rsync, so it is taken to have --chown.
	last := f.programs.Runs()[1].Args
	if !slices.Contains(last, "--chown=vagrant:vagrant") {
		t.Errorf("--rsync-chown: %q", last)
	}
}

func TestRsyncNotReady(t *testing.T) {
	f := booted(t)
	f.comm.NotReady = true
	if code, err := f.run(); code != 1 || err != nil {
		t.Fatal(code, err)
	}
	f.h.Expect("not ready for rsync")
	if len(f.programs.Runs()) != 0 {
		t.Error("rsync ran")
	}
}

func TestRsyncNotCreated(t *testing.T) {
	h := harness.New(t, file)
	comm := &remote.Communicator{}
	code, err := h.Run(Command(h.Registry, remote.Connect(comm), remote.Detect(&remote.Guest{})))
	if code != 1 || err != nil {
		t.Fatal(code, err)
	}
	h.Expect("not ready for rsync")
}

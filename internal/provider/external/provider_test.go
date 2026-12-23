package external

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

func (h *harness) wantCalls(want ...string) {
	h.t.Helper()
	got := h.world.journal(h.t)
	if err := os.Remove(filepath.Join(h.world.dir, "journal")); err != nil && !errors.Is(err, os.ErrNotExist) {
		h.t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		h.t.Errorf("the plugin did %q, want %q", got, want)
	}
}

func (h *harness) wantGuest(want ...string) {
	h.t.Helper()
	if got := h.guest.took(); !slices.Equal(got, want) {
		h.t.Errorf("in the guest %q, want %q", got, want)
	}
}

func TestLifecycle(t *testing.T) {
	h := newHarness(t, "full", `  config.vm.hostname = "web"
  config.vm.provision "shell", inline: "true"
  config.vm.network "forwarded_port", guest: 80, host: 8080, host_ip: "127.0.0.1", auto_correct: true
  config.vm.provider "full" do |p|
    p.size = 3
    p.tags = ["a", 1.5]
  end`)
	h.do("up")
	h.wantCalls("started", "usable", "check", "create", "start")
	h.wantGuest("secure", "hostname web", "folders", "provision")
	if st, id := h.state(); st != running || id != "m1" {
		t.Errorf("state %q, ID %q", st, id)
	}
	made, err := h.world.read("m1")
	if err != nil {
		t.Fatal(err)
	}
	wantPorts := []sdk.ForwardedPort{{Guest: 80, Host: 8080, HostIP: "127.0.0.1", Protocol: "tcp", AutoCorrect: true}}
	if !reflect.DeepEqual(made.Ports, wantPorts) || made.Box != nil ||
		!reflect.DeepEqual(made.Settings, sdk.Values{"size": 3.0, "tags": []any{"a", 1.5}}) {
		t.Errorf("made %+v", made)
	}
	h.wantCalls("started", "usable")

	h.do("up") // it runs already
	h.wantCalls("started", "usable")
	h.wantGuest("provision")
	h.do("provision")
	h.wantGuest("provision")
	h.wantCalls("started", "usable")
	h.do("reload")
	h.wantCalls("started", "usable", "check", "halt", "start")
	h.do("suspend")
	h.do("suspend")
	h.do("up")
	h.do("suspend")
	h.do("resume")
	h.wantCalls("started", "usable", "suspend", "started", "usable", "started", "usable", "resume",
		"started", "usable", "suspend", "started", "usable", "resume")
	h.do("halt", func(r *action.Run) { core.ForceHaltKey.Set(r, true) })
	h.do("halt")
	h.wantCalls("started", "usable", "force-halt", "started", "usable")
	if err := h.run("resume"); !errors.Is(err, ErrNotSuspended) {
		t.Errorf("resume of a machine that is off: %v", err)
	}
	h.do("up")
	h.do("destroy")
	h.nothingLeft()
	h.do("destroy")
	h.do("halt")
}

func TestSnapshots(t *testing.T) {
	h := newHarness(t, "full", "")
	named := func(req core.SnapshotRequest) func(*action.Run) {
		return func(r *action.Run) { core.SnapshotKey.Set(r, req) }
	}
	if err := h.run("snapshot_restore", named(core.SnapshotRequest{Name: "one"})); !errors.Is(err, ErrNoMachine) {
		t.Errorf("without a machine: %v", err)
	}
	h.do("up")
	h.do("snapshot_save", named(core.SnapshotRequest{Name: "one"}))
	m, done := h.machine()
	defer done()
	names, err := m.Provider().(core.Snapshotter).Snapshots(t.Context())
	if err != nil || !slices.Equal(names, []string{"one"}) {
		t.Errorf("snapshots %q, %v", names, err)
	}
	if err := h.run("snapshot_restore", named(core.SnapshotRequest{Name: "two"})); !errors.Is(err, ErrSnapshotNotFound) {
		t.Errorf("a snapshot that is not there: %v", err)
	}
	h.wantCalls("started", "usable", "started", "usable", "check", "create", "start",
		"started", "usable", "save", "started", "usable", "snapshots", "started", "usable", "snapshots")
}

func TestSnapshotRestore(t *testing.T) {
	h := newHarness(t, "full", "")
	named := func(req core.SnapshotRequest) func(*action.Run) {
		return func(r *action.Run) { core.SnapshotKey.Set(r, req) }
	}
	h.do("up")
	h.do("snapshot_save", named(core.SnapshotRequest{Name: "one"}))
	h.wantCalls("started", "usable", "check", "create", "start", "started", "usable", "save")
	h.do("snapshot_restore", named(core.SnapshotRequest{Name: "one", Delete: true}))
	h.wantCalls("started", "usable", "snapshots", "check", "force-halt", "restore", "unsave", "start")
	if st, _ := h.state(); st != running {
		t.Errorf("state %q", st)
	}
}

func TestOnlyWhatThePluginCan(t *testing.T) {
	h := newHarness(t, "boxed", "  config.vm.box = \"test/box\"")
	h.addBox()
	m, done := h.machine()
	defer done()
	if _, ok := m.Provider().(core.Snapshotter); ok {
		t.Error("the provider claims to keep snapshots")
	}
	if _, ok := m.Provider().(core.PortLister); ok {
		t.Error("the provider claims to forward ports")
	}
	for _, name := range []action.Name{"suspend", "resume", "snapshot_save", "package"} {
		if err := m.Action(t.Context(), name); !errors.Is(err, core.ErrUnsupportedAction) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestBox(t *testing.T) {
	h := newHarness(t, "boxed", "  config.vm.box = \"test/box\"")
	h.addBox()
	h.do("up")
	made, err := h.world.read("m1")
	if err != nil {
		t.Fatal(err)
	}
	if b := made.Box; b == nil || b.Name != "test/box" || b.Format != "virtualbox" {
		t.Fatalf("the box is %+v", b)
	}
	if _, err := os.Stat(filepath.Join(made.Box.Dir, "metadata.json")); err != nil {
		t.Error(err)
	}
	h.do("destroy")
	h.nothingLeft()
}

// What cannot be carried out is refused before anything is made.
func TestRefusals(t *testing.T) {
	for name, tt := range map[string]struct {
		provider, lines string
		want            error
		says            string
	}{
		"setting": {"full", "config.vm.provider \"full\" do |p|\n p.colour = \"red\"\nend", ErrPlugin, `unknown setting "colour"`},
		"network": {"full", `config.vm.network "private_network", ip: "10.0.0.2"`, ErrUnsupported, "private_network"},
		"ports":   {"boxed", "config.vm.box = \"test/box\"\nconfig.vm.network \"forwarded_port\", guest: 80, host: 8080", ErrUnsupported, "forwards no ports"},
		"port option": {
			"full", `config.vm.network "forwarded_port", guest: 80, host: 8080, guest_ip: "10.0.0.2"`,
			ErrUnsupported, "guest_ip",
		},
		"communicator": {"full", `config.vm.communicator = "winrm"`, ErrUnsupported, "winrm"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tt.provider, tt.lines)
			if err := h.run("up"); !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.says) {
				t.Errorf("got %v", err)
			}
			if slices.Contains(h.world.journal(t), "create") {
				t.Error("a machine was created")
			}
			h.nothingLeft()
		})
	}
}

func TestDefaultFolderWithoutRsync(t *testing.T) {
	h := newHarness(t, "full", "  config.vm.box = \"ignored\"")
	h.folders.noType = true
	h.do("up")
	h.wantGuest("secure", "provision")
	text := h.ui.Text()
	for _, want := range []string{"is not shared as /vagrant", "config.vm.box"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is not said in\n%s", want, text)
		}
	}
	h.write("  config.vm.synced_folder \"x\", \"/x\"")
	if err := h.run("reload"); err == nil || !strings.Contains(err.Error(), "rsync") {
		t.Errorf("a folder of the project: %v", err)
	}
	if st, _ := h.state(); st != running {
		t.Errorf("a refused reload left the machine %q", st)
	}
}

func TestSSHInfo(t *testing.T) {
	h := newHarness(t, "full", "")
	h.do("up")
	if got := h.guest.login; got.Host != "127.0.0.1" || got.Port != 2222 || got.Username != "vagrant" ||
		!slices.Equal(got.PrivateKeyPaths, []string{"insecure"}) {
		t.Errorf("login %+v", got)
	}
	answer := func(text string) (*core.SSHInfo, error) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(h.world.dir, "ssh-info"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		m, done := h.machine()
		defer done()
		return m.Provider().SSHInfo(t.Context())
	}
	if got, err := answer("null"); got != nil || err != nil {
		t.Errorf("not known yet: %+v, %v", got, err)
	}
	got, err := answer(`{"Host":"box.example","Username":"root"}`)
	if err != nil || got.Host != "box.example" || got.Port != 22 || got.Username != "root" {
		t.Errorf("%+v, %v", got, err)
	}
	for _, bad := range []string{
		`{"Host":""}`, `{"Host":"-oProxyCommand=x"}`, `{"Host":"a b"}`, `{"Host":"h","Port":70000}`,
		`{"Host":"h","Username":"-l"}`, `{"Host":"h","PrivateKeyPaths":["relative"]}`,
	} {
		if got, err := answer(bad); !errors.Is(err, ErrAnswer) {
			t.Errorf("%s: %+v, %v", bad, got, err)
		}
	}
	h.write("  config.ssh.host = \"mine\"\n  config.ssh.port = 99\n  config.ssh.username = \"me\"")
	if got, err := answer(`{"Host":"h","Port":1,"Username":"root"}`); err != nil || got.Host != "mine" || got.Port != 99 || got.Username != "me" {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestBadIDs(t *testing.T) {
	for name, id := range map[string]string{
		"none": "none", "space": " m", "control": "a\nb", "long": strings.Repeat("x", longestID+1),
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, "full", "")
			if err := os.WriteFile(filepath.Join(h.world.dir, "next-id"), []byte(id), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := h.run("up"); !errors.Is(err, ErrAnswer) && !errors.Is(err, ErrPlugin) {
				t.Errorf("got %v", err)
			}
			if st, got := h.state(); st != core.StateNotCreated || got != "" {
				t.Errorf("state %q, ID %q", st, got)
			}
		})
	}
}

// A machine that boots and does not answer is kept, as with other providers.
func TestBootTimeout(t *testing.T) {
	h := newHarness(t, "full", "  config.vm.boot_timeout = 1")
	h.guest.unready = true
	if err := h.run("up"); !errors.Is(err, ErrBootTimeout) {
		t.Errorf("got %v", err)
	}
	if st, id := h.state(); st != running || id != "m1" {
		t.Errorf("state %q, ID %q", st, id)
	}
}

func TestMachineStopsWhileBooting(t *testing.T) {
	h := newHarness(t, "full", "")
	h.guest.unready = true
	go func() {
		for range 1000 {
			if m, err := h.world.read("m1"); err == nil && m.State == sdk.Running {
				if h.world.change("m1", func(m *fakeMachine) { m.State = sdk.Stopped }) == nil {
					return
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	if err := h.run("up"); !errors.Is(err, ErrBootBadState) {
		t.Errorf("got %v", err)
	}
}

func TestFailedProvisionKeepsTheMachine(t *testing.T) {
	h := newHarness(t, "full", "")
	h.provisioning.err = errors.New("the script failed")
	if err := h.run("up"); err == nil {
		t.Error("up went well")
	}
	if st, _ := h.state(); st != running {
		t.Errorf("state %q", st)
	}
}

// Nothing would remember exports and shares that are left, so the machine stays.
func TestDestroyKeepsTheMachineWhenItsFoldersAreNotCleaned(t *testing.T) {
	h := newHarness(t, "full", "")
	h.do("up")
	h.folders.cleanErr = errors.New("still shared")
	if err := h.run("destroy"); !errors.Is(err, h.folders.cleanErr) {
		t.Fatalf("err = %v, want the failure of the folders", err)
	}
	h.folders.cleanErr = nil
	h.do("halt")
	h.do("destroy")
	h.nothingLeft()
}

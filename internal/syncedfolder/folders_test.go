package syncedfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

func vagrantfile(lines ...string) string {
	return "Vagrant.configure(\"2\") do |config|\n  config.vm.box = \"b\"\n  " +
		strings.Join(lines, "\n  ") + "\nend\n"
}

// setup is a project with a "src" directory, its machine of the provider
// "virtualbox" unless another is named, and the folders under test.
func setup(t *testing.T, programs *remote.Programs, provider string, lines ...string) (*harness.Harness, core.MachineContext, Options) {
	t.Helper()
	h := harness.New(t, vagrantfile(lines...))
	if err := h.Registry.RegisterProvider(h.World.Descriptor("virtualbox")); err != nil {
		t.Fatal(err)
	}
	h.Write("src/file", "x")
	h.Runner = programs
	m, _ := remote.Machine(t, h, provider)
	return h, m, Options{Platform: hostPlatform(h), Runner: programs, Home: homeOf(t, h), Scrubber: h.Scrubber}
}

func TestCheck(t *testing.T) {
	noRsync := []string{"rsync"}
	for _, tt := range []struct {
		name, provider string
		missing        []string
		line           string
		want           error
	}{
		{"default on virtualbox", "virtualbox", noRsync, `config.vm.synced_folder "src", "/src"`, nil},
		{"default elsewhere is rsync", "fake", nil, `config.vm.synced_folder "src", "/src"`, nil},
		{"no default at all", "fake", noRsync, `config.vm.synced_folder "src", "/src"`, ErrNoDefaultType},
		{"virtualbox elsewhere", "fake", nil, `config.vm.synced_folder "src", "/src", type: "virtualbox"`, ErrUnusable},
		{"rsync missing", "virtualbox", noRsync, `config.vm.synced_folder "src", "/src", type: "rsync"`, ErrRsyncNotFound},
		{"nfs", "virtualbox", nil, `config.vm.synced_folder "src", "/src", type: "nfs"`, ErrNFSNotSupported},
		{"smb", "virtualbox", nil, `config.vm.synced_folder "src", "/src", type: "smb"`, ErrSMBNotSupported},
		{"only nfs allowed", "virtualbox", nil, `config.vm.allowed_synced_folder_types = [:nfs]`, ErrNFSNotSupported},
		{"nfs that does not work, then rsync", "virtualbox", nil, `config.vm.allowed_synced_folder_types = [:nfs, :rsync]`, nil},
		{"automount", "virtualbox", nil, `config.vm.synced_folder "src", "/src", automount: true`, ErrUnsupported},
		{"mount options of rsync", "virtualbox", nil,
			`config.vm.synced_folder "src", "/src", type: "rsync", mount_options: ["ro"]`, ErrUnsupported},
		{"rsync glob", "virtualbox", nil, `config.vm.synced_folder "src", "/s*", type: "rsync"`, ErrInvalid},
		{"owner that is an option", "virtualbox", nil,
			`config.vm.synced_folder "src", "/src", owner: "-R"`, ErrInvalid},
		{"two shares of one name", "virtualbox", nil,
			"config.vm.synced_folder \"src\", \"/a b\"\n  config.vm.synced_folder \"src\", \"/a_b\"", ErrInvalid},
		{"share name that is an option", "virtualbox", nil,
			`config.vm.synced_folder "src", "/src", id: "-x"`, ErrInvalid},
		{"missing host path", "virtualbox", nil, `config.vm.synced_folder "none", "/src"`, ErrHostPath},
		{"host path to create", "virtualbox", nil, `config.vm.synced_folder "none", "/src", create: true`, nil},
		{"host path is a file", "virtualbox", nil, `config.vm.synced_folder "src/file", "/src", create: true`, ErrHostPath},
		{"disabled", "virtualbox", noRsync, `config.vm.synced_folder "src", "/src", type: "nfs", disabled: true`, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h, m, o := setup(t, &remote.Programs{Missing: tt.missing}, tt.provider, tt.line)
			err := New(o).Check(m)
			if !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) {
				t.Errorf("Check: %v, want %v", err, tt.want)
			}
			if _, err := os.Stat(filepath.Join(h.Root, "none")); err == nil {
				t.Error("Check created a directory")
			}
		})
	}
}

type shareHost struct{ calls [][]core.Share }

func (s *shareHost) SetShares(_ context.Context, shares []core.Share) error {
	s.calls = append(s.calls, shares)
	return nil
}

func followed(t *testing.T, elem ...string) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(filepath.Join(elem...))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPrepare(t *testing.T) {
	h, m, o := setup(t, &remote.Programs{}, "virtualbox",
		`config.vm.synced_folder "new/dir", "/made", create: true, SharedFoldersEnableSymlinksCreate: false`,
		`config.vm.synced_folder "src", "/data/in", id: "data/in"`,
		`config.vm.synced_folder "src", "/copy", type: "rsync", rsync__exclude: "*.log", rsync__auto: false`,
		`config.vm.synced_folder "src", "/off", disabled: true`)
	host := &shareHost{}
	if err := New(o).Prepare(context.Background(), m, host); err != nil {
		t.Fatal(err)
	}
	want := []core.Share{
		{Name: "made", HostPath: followed(t, h.Root, "new", "dir")},
		{Name: "data_in", HostPath: followed(t, h.Root, "src"), SymlinksCreate: true},
		{Name: "vagrant", HostPath: followed(t, h.Root), SymlinksCreate: true},
	}
	if len(host.calls) != 1 || !slices.Equal(host.calls[0], want) {
		t.Errorf("shares:\n%+v\nwant\n%+v", host.calls, want)
	}
	stored, err := Remembered(m)
	if err != nil || len(stored) != 1 {
		t.Fatalf("remembered %+v, %v", stored, err)
	}
	if got := stored[0]; got.GuestPath != "/copy" || got.Auto || !got.Chown || got.Args != nil ||
		!slices.Equal(got.Exclude, []string{"*.log"}) || got.HostPath != followed(t, h.Root, "src") {
		t.Errorf("remembered %+v", got)
	}
}

func TestPrepareTurnsLinksOffAndForgets(t *testing.T) {
	h, m, o := setup(t, &remote.Programs{}, "virtualbox", `config.vm.synced_folder ".", "/vagrant", disabled: true`)
	h.Env["VAGRANT_DISABLE_VBOXSYMLINKCREATE"] = "1"
	if err := remember(m, []RsyncFolder{{ID: "old"}}); err != nil {
		t.Fatal(err)
	}
	host := &shareHost{}
	if err := New(o).Prepare(context.Background(), m, host); err != nil {
		t.Fatal(err)
	}
	// An empty list removes the shares of an earlier boot.
	if len(host.calls) != 1 || len(host.calls[0]) != 0 {
		t.Errorf("shares: %+v", host.calls)
	}
	if stored, err := Remembered(m); err != nil || len(stored) != 0 {
		t.Errorf("remembered %+v, %v", stored, err)
	}
}

func TestEnableMounts(t *testing.T) {
	_, m, o := setup(t, &remote.Programs{}, "virtualbox",
		`config.vm.synced_folder "src", "/srv/deep/er", owner: "www", group: "web", mount_options: ["ro", "dmode=775"]`,
		`config.vm.synced_folder "src", "/srv"`,
		`config.vm.synced_folder "src", nil, id: "unmounted"`)
	c, g := &remote.Communicator{}, &remote.Guest{}
	err := New(o).Enable(context.Background(), core.FolderTarget{Machine: m, Communicator: c, Guest: g})
	if err != nil {
		t.Fatal(err)
	}
	want := []core.SharedMount{
		{Name: "srv", GuestPath: "/srv"},
		{Name: "vagrant", GuestPath: "/vagrant"},
		{Name: "srv_deep_er", GuestPath: "/srv/deep/er", Owner: "www", Group: "web", Options: []string{"ro", "dmode=775"}},
	}
	if got := g.Mounts(); !reflect.DeepEqual(got, want) {
		t.Errorf("mounts:\n%+v\nwant\n%+v", got, want)
	}
	err = New(o).Enable(context.Background(),
		core.FolderTarget{Machine: m, Communicator: c, Guest: remote.BareGuest{}})
	if !errors.Is(err, ErrGuest) {
		t.Errorf("a guest that cannot mount: %v", err)
	}
}

// The provider refuses a share name with a slash or a backslash.
func TestShareName(t *testing.T) {
	for id, want := range map[string]string{
		"/vagrant": "vagrant", `\a\b/c d`: "a_b_c_d", "//x": "_x", "plain": "plain",
	} {
		if got := shareName(id); got != want {
			t.Errorf("%q: %q, want %q", id, got, want)
		}
	}
}

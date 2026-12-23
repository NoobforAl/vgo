package syncedfolder

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

// hostPlatform is a host whose files belong to the user 1000 and the group 1001,
// and where vgo is no administrator.
func hostPlatform(h *harness.Harness) platform.Platform {
	p := h.Platform()
	p.IsAdmin = func() (bool, error) { return false, nil }
	p.Owner = func(string) (uint32, uint32, error) { return 1000, 1001, nil }
	return p
}

func homeOf(t *testing.T, h *harness.Harness) *state.Home {
	t.Helper()
	home, err := state.NewHome(h.Platform())
	if err != nil {
		t.Fatal(err)
	}
	return home
}

// addressed is a machine whose provider tells the addresses of NFS.
type addressed struct {
	core.MachineContext
	core.Provider
	addresses core.NFSAddresses
	checkErr  error
	id        string
}

func (a *addressed) CheckNFS() error { return a.checkErr }

func (a *addressed) NFSAddresses(context.Context) (core.NFSAddresses, error) { return a.addresses, nil }

type nfsMachine struct {
	core.MachineContext
	p *addressed
}

func (m nfsMachine) Provider() core.Provider { return m.p }

func (m nfsMachine) ID() string { return m.p.id }

// mounter is a guest that records what it mounts over the network.
type mounter struct {
	remote.Guest
	nfs       []core.NFSMount
	smb       []core.SMBMount
	passwords []string
	reachable string
}

func (g *mounter) InstallNFS(context.Context, core.Communicator) error { return nil }
func (g *mounter) InstallSMB(context.Context, core.Communicator) error { return nil }

func (g *mounter) MountNFS(_ context.Context, _ core.Communicator, m core.NFSMount) error {
	g.nfs = append(g.nfs, m)
	return nil
}

func (g *mounter) ReachableHost(context.Context, core.Communicator, []string) (string, error) {
	return g.reachable, nil
}

func (g *mounter) MountSMB(_ context.Context, _ core.Communicator, m core.SMBMount) error {
	err := m.Password.Use(func(p []byte) error {
		g.passwords = append(g.passwords, string(p))
		return nil
	})
	m.Password = nil
	g.smb = append(g.smb, m)
	return err
}

const etab = "/var/lib/nfs/etab"

// nfsSetup is a Linux host with an NFS server that runs, below a directory of
// the test, and a machine that uses it.
func nfsSetup(t *testing.T, exports string, lines ...string) (*manager, nfsMachine, *remote.Programs, *harness.Harness) {
	t.Helper()
	programs := &remote.Programs{}
	h, inner, o := setup(t, programs, "virtualbox", lines...)
	s := newManager(o)
	s.nfs.root = t.TempDir()
	h.Write("unused", "")
	for name, text := range map[string]string{exportsPath: exports, "/run/systemd/system/x": "", etab: ""} {
		path := s.nfs.path(name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The server reads the file as it is then.
	programs.Answer = func(c process.Command) (process.Result, error) {
		if slices.Contains(c.Args, "-ra") {
			serve(t, s)
		}
		return process.Result{}, nil
	}
	p := &addressed{id: "id-1", addresses: core.NFSAddresses{Host: "192.168.56.1", Machine: []string{"192.168.56.10"}}}
	return s, nfsMachine{inner, p}, programs, h
}

// serve writes the table of the server from the exports file.
func serve(t *testing.T, s *manager) {
	t.Helper()
	var out strings.Builder
	for line := range strings.Lines(exportsOf(t, s)) {
		if path, client, ok := strings.Cut(strings.TrimSpace(line), " "); ok && strings.HasPrefix(path, "/") || strings.HasPrefix(path, "C") {
			out.WriteString(path + "\t" + client + "\n")
		}
	}
	if err := os.WriteFile(s.nfs.path(etab), []byte(out.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func exportsOf(t *testing.T, s *manager) string {
	t.Helper()
	data, err := os.ReadFile(s.nfs.path(exportsPath))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const others = "# mine\n/srv *(ro)\n\n# VAGRANT-BEGIN: 1000 id-1\n/old 10.0.0.1(rw)\n# VAGRANT-END: 1000 id-1\n"

func TestNFSExportsAndCleansUp(t *testing.T) {
	s, m, programs, h := nfsSetup(t, others,
		`config.vm.synced_folder "src", "/data", type: "nfs", mount_options: ["ro"], nfs_version: 4`,
		`config.vm.synced_folder ".", "/vagrant", disabled: true`)
	g := &mounter{}
	target := core.FolderTarget{Machine: m, Communicator: &remote.Communicator{}, Guest: g}
	if err := s.Check(m); err != nil {
		t.Fatal(err)
	}
	if err := s.Enable(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	host := followed(t, h.Root, "src")
	after := exportsOf(t, s)
	rest, ok := strings.CutPrefix(after, others)
	if !ok || !strings.HasPrefix(rest, beginMark) ||
		!strings.Contains(rest, "\n"+octalPath(host)+" 192.168.56.10(rw,no_subtree_check,all_squash,anonuid=1000,anongid=1001,fsid=") {
		t.Errorf("exports:\n%s", after)
	}
	if len(g.nfs) != 1 || g.nfs[0].Host != "192.168.56.1" || g.nfs[0].HostPath != host ||
		!slices.Equal(g.nfs[0].Options, []string{"vers=4", "ro"}) {
		t.Errorf("mounted %+v", g.nfs)
	}

	// Nothing changes, so nothing is written and sudo does not ask.
	before := len(programs.Runs())
	if err := s.Enable(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	for _, c := range programs.Runs()[before:] {
		if c.Path == "/bin/sudo" {
			t.Errorf("ran %v again", c.Args)
		}
	}

	if err := s.Cleanup(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if got := exportsOf(t, s); got != others {
		t.Errorf("after the cleanup:\n%s", got)
	}
}

func TestNFSPutsTheOldFileBack(t *testing.T) {
	s, m, programs, _ := nfsSetup(t, others, `config.vm.synced_folder "src", "/data", type: "nfs"`)
	programs.Answer = func(c process.Command) (process.Result, error) {
		if slices.Contains(c.Args, "-ra") {
			return process.Result{ExitCode: 1, Stderr: []byte("no")}, nil
		}
		return process.Result{}, nil
	}
	err := s.Enable(t.Context(), core.FolderTarget{Machine: m, Communicator: &remote.Communicator{}, Guest: &mounter{}})
	if !errors.Is(err, ErrExports) || exportsOf(t, s) != others {
		t.Errorf("%v, exports:\n%s", err, exportsOf(t, s))
	}
}

// A start script may say that all is well when nothing runs.
func TestNFSNoticesAServerThatDoesNotStart(t *testing.T) {
	s, m, programs, _ := nfsSetup(t, others, `config.vm.synced_folder "src", "/data", type: "nfs"`)
	programs.Answer = func(c process.Command) (process.Result, error) {
		if slices.Contains(c.Args, "is-active") {
			return process.Result{ExitCode: 3}, nil
		}
		serve(t, s)
		return process.Result{}, nil
	}
	err := s.Enable(t.Context(), core.FolderTarget{Machine: m, Communicator: &remote.Communicator{}, Guest: &mounter{}})
	if !errors.Is(err, ErrNFSServer) || exportsOf(t, s) != others {
		t.Errorf("%v, exports:\n%s", err, exportsOf(t, s))
	}
}

// Blocks of machines that are gone go; those of other users, other state
// directories and Vagrant stay.
func TestNFSPrunes(t *testing.T) {
	s, m, _, _ := nfsSetup(t, "", `config.vm.synced_folder "src", "/data", type: "nfs"`)
	own, err := s.blockKey(m)
	if err != nil {
		t.Fatal(err)
	}
	gone, elsewhere, user := own, own, own
	gone.machine, elsewhere.machine, user.machine = "gone", "theirs", "users"
	elsewhere.home, user.uid = "0000", "99999"
	text := others + block(gone, []string{"/gone 10.0.0.1(rw)"}) + block(elsewhere, []string{"/a b"}) + block(user, []string{"/c d"})
	if err := os.WriteFile(s.nfs.path(exportsPath), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	err = s.Enable(t.Context(), core.FolderTarget{Machine: m, Communicator: &remote.Communicator{}, Guest: &mounter{}})
	if err != nil {
		t.Fatal(err)
	}
	got := exportsOf(t, s)
	for part, want := range map[string]bool{"/gone": false, "theirs": true, "users": true, others: true, own.String(): true} {
		if strings.Contains(got, part) != want {
			t.Errorf("%q is there: %v, want %v\n%s", part, !want, want, got)
		}
	}
}

func TestNFSRefuses(t *testing.T) {
	folder := func(more string) string { return `config.vm.synced_folder "src", "/data", type: "nfs"` + more }
	for name, tt := range map[string]struct {
		line   string
		change func(*manager, nfsMachine, *remote.Programs)
		want   error
	}{
		"windows host":    {folder(""), func(s *manager, _ nfsMachine, _ *remote.Programs) { s.nfs.o.Platform.OS = "windows" }, ErrNFSNotSupported},
		"no server":       {folder(""), func(s *manager, _ nfsMachine, p *remote.Programs) { p.Missing = []string{s.nfs.server()} }, ErrNFSNotSupported},
		"no sudo":         {folder(""), func(_ *manager, _ nfsMachine, p *remote.Programs) { p.Missing = []string{"sudo"} }, ErrNFSNotSupported},
		"turned off":      {folder("\n  config.nfs.functional = false"), nil, ErrNFSNotSupported},
		"no network":      {folder(""), func(_ *manager, m nfsMachine, _ *remote.Programs) { m.p.checkErr = ErrNFSAddress }, ErrNFSAddress},
		"option breaks":   {folder(`, linux__nfs_options: ["rw) *(rw"]`), nil, ErrInvalid},
		"option newline":  {folder(`, linux__nfs_options: ["rw\n/etc *(rw)"]`), nil, ErrInvalid},
		"mapping":         {folder(`, map_uid: "0,no_root_squash"`), nil, ErrInvalid},
		"general mapping": {folder("\n  config.nfs.map_uid = \"0,x\""), nil, ErrInvalid},
		"version":         {folder(`, nfs_version: "3,nolock"`), nil, ErrInvalid},
		"two ways": {folder("") + "\n  config.vm.synced_folder \"src\", \"/b\", type: \"nfs\", linux__nfs_options: [\"ro\"]", nil,
			ErrNFSDupePerms},
		"directory of root": {folder(""), func(s *manager, _ nfsMachine, _ *remote.Programs) {
			s.Platform.Owner = func(string) (uint32, uint32, error) { return 0, 0, nil }
		}, ErrInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			s, m, programs, _ := nfsSetup(t, others, tt.line)
			if tt.change != nil {
				tt.change(s, m, programs)
			}
			if err := s.Check(m); !errors.Is(err, tt.want) {
				t.Errorf("Check: %v, want %v", err, tt.want)
			}
		})
	}
}

func TestNFSRefusesAddresses(t *testing.T) {
	for _, bad := range []core.NFSAddresses{
		{Host: "192.168.56.1"},
		{Host: "192.168.56.1", Machine: []string{"*"}},
		{Host: "192.168.56.1", Machine: []string{"10.0.0.1(rw) *"}},
		{Host: "192.168.56.1", Machine: []string{"0.0.0.0"}},
		{Host: "", Machine: []string{"10.0.0.1"}},
	} {
		s, m, _, _ := nfsSetup(t, others, `config.vm.synced_folder "src", "/data", type: "nfs"`)
		m.p.addresses = bad
		err := s.Enable(t.Context(), core.FolderTarget{Machine: m, Communicator: &remote.Communicator{}, Guest: &mounter{}})
		if !errors.Is(err, ErrNFSAddress) || exportsOf(t, s) != others {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

// A machine ID that would end the marker is refused.
func TestNFSRefusesAnID(t *testing.T) {
	s, m, _, _ := nfsSetup(t, others, `config.vm.synced_folder "src", "/data", type: "nfs"`)
	m.p.id = "x\n/etc *(rw)"
	if _, err := s.blockKey(m); err == nil {
		t.Error("the ID was taken")
	}
}

func TestExportLines(t *testing.T) {
	client := []netip.Addr{netip.MustParseAddr("10.0.0.2")}
	evil := "/a b\"c\\d\n/etc *(rw,no_root_squash)#é"
	line := linuxLines([]nfsExport{{path: evil, options: []string{"rw"}}}, client)[0]
	path, rest, _ := strings.Cut(line, " ")
	if strings.ContainsAny(path, "\n\"#(* ") || fromOctal(path) != evil || rest != "10.0.0.2(rw)" {
		t.Errorf("line %q", line)
	}
	if !served(path+"\t10.0.0.2(rw,fsid=1)\n", []nfsExport{{path: evil}}, client) || served("", []nfsExport{{path: evil}}, client) {
		t.Error("served is wrong")
	}
	for _, bad := range []string{`/a"b`, `/a\b`, "/a\nb"} {
		if _, err := darwinLines([]nfsExport{{path: bad}}, client); !errors.Is(err, ErrInvalid) {
			t.Errorf("macOS, %q: %v", bad, err)
		}
	}
	options, err := darwinOptions("x", nil, "501", "20")
	if err != nil {
		t.Fatal(err)
	}
	got, err := darwinLines([]nfsExport{{path: "/Users/me/a b/c", options: options}, {path: "/Users/me/a b", options: options}}, client)
	want := []string{`"/Users/me/a b" -alldirs -mapall=501:20 10.0.0.2`, `"/Users/me/a b/c" -alldirs -mapall=501:20 10.0.0.2`}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("macOS: %q, %v", got, err)
	}
}

func TestEditBlocks(t *testing.T) {
	key := blockKey{"1", "h", "m"}
	keep := func(_ blockKey, text string) string { return text }
	for name, damaged := range map[string]string{
		"no end":    beginMark + key.String() + "\n/x y\n",
		"nested":    beginMark + key.String() + "\n" + block(key, nil),
		"other end": beginMark + key.String() + "\n" + endMark + "1 h other\n",
		"no key":    beginMark + "m\n" + endMark + "m\n",
	} {
		if _, err := editBlocks(damaged, keep); !errors.Is(err, ErrExportsDamaged) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for before, want := range map[string]string{"": "B", "/a b": "/a b\nB", "/a b\n": "/a b\nB", "/a \\\n": "/a \\\n\nB"} {
		if got := appendBlock(before, "B"); got != want {
			t.Errorf("append to %q: %q", before, got)
		}
	}
}

func TestBoxMayNotExportOutside(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "in"), 0o750); err != nil {
		t.Fatal(err)
	}
	f := folder{kind: TypeNFS}
	f.set.TypeFromBox = true
	paths := map[string]bool{
		root: true, filepath.Join(root, "in"): true, filepath.Join(root, "new", "dir"): true,
		outside: false, filepath.Dir(root): false, filepath.Join(outside, "new"): false,
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err == nil {
		paths[link], paths[filepath.Join(link, "new")] = false, false
	}
	for path, good := range paths {
		f.host = path
		if err := checkFromBox(root, f); (err == nil) != good || !good && !errors.Is(err, ErrFromBox) {
			t.Errorf("%s: %v", path, err)
		}
	}
	f.set.TypeFromBox = false
	f.host = outside
	if err := checkFromBox(root, f); err != nil {
		t.Errorf("the user's own choice: %v", err)
	}
}

func TestDarwinServer(t *testing.T) {
	p := &remote.Programs{}
	s := newManager(Options{Platform: platform.Platform{OS: darwin, IsAdmin: func() (bool, error) { return false, nil }}, Runner: p})
	s.nfs.root = t.TempDir()
	if err := s.nfs.usable(); err != nil {
		t.Fatal(err)
	}
	running, err := s.nfs.running(t.Context())
	if err != nil || !running || !slices.Equal(s.nfs.reload(), []string{"/bin/nfsd", "update"}) {
		t.Errorf("running %v, %v, reload %q", running, err, s.nfs.reload())
	}
	if _, start := s.nfs.manager(); !slices.Equal(start, []string{"nfsd", "restart"}) {
		t.Errorf("start %q", start)
	}
}

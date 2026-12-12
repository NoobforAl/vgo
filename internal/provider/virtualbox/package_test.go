// SPDX-License-Identifier: MIT

package virtualbox

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/config/rubyfile"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
)

// The fake export writes an appliance, as VirtualBox does.
func init() {
	fakeCommands["export"] = func(f *fakeVBox, a []string) (process.Result, bool) {
		vm := f.find(a[1])
		if vm == nil {
			return notFound(a[1]), true
		}
		if stderr := vm.extra["export_error"]; len(stderr) > 0 {
			return process.Result{ExitCode: 1, Stderr: []byte(stderr[0])}, true
		}
		ovf := a[slices.Index(a, "--output")+1]
		for name, content := range map[string]string{ovf: testOVF, filepath.Join(filepath.Dir(ovf), "disk.vmdk"): "disk"} {
			if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
				return process.Result{ExitCode: 1, Stderr: []byte("VBoxManage: error: " + err.Error())}, true
			}
		}
		return process.Result{Stderr: []byte("0%...50%...100%\nSuccessfully exported 1 machine(s).\n")}, true
	}
}

const packageProject = `Vagrant.configure("2") do |c|
  c.vm.box = "test/box"
end
`

const machineKey = "-----the key of this machine-----\n"

// packagable brings a machine up and gives it a key of its own.
func packagable(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t, packageProject)
	h.addBox()
	h.folders.shares = []core.Share{{Name: "vagrant", HostPath: h.project}}
	m := h.up()
	if err := m.Data().WriteFile(privateKeyFile, []byte(machineKey)); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *harness) pack(req core.PackageRequest) error {
	h.t.Helper()
	_, err := h.run("package", func(r *action.Run) { core.PackageKey.Set(r, req) })
	return err
}

// file writes a file under the directory of the test.
func (h *harness) file(name, content string) string {
	h.t.Helper()
	path := filepath.Join(h.project, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		h.t.Fatal(err)
	}
	return path
}

func boxContents(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for r := tar.NewReader(z); ; {
		header, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		out[header.Name] = string(data)
	}
}

// nothingLeft checks that no copy of the machine stays in vgo's home.
func (h *harness) nothingLeft() {
	h.t.Helper()
	left, err := filepath.Glob(filepath.Join(h.home.Dir(), "tmp", "package-*"))
	if err != nil || len(left) > 0 {
		h.t.Errorf("left behind: %v %v", left, err)
	}
}

// TestPackagedBoxLogsIn packages a machine, adds the box and brings a new
// machine up from it: vgo has to read the Vagrantfile in the box and log in with
// the key the box carries.
func TestPackagedBoxLogsIn(t *testing.T) {
	h := packagable(t)
	h.vbox.vms[0].shares = append(h.vbox.vms[0].shares, "by-hand")
	mac := h.vbox.vms[0].macs[1]
	h.file("extra/deep/notes.txt", "notes")
	out := filepath.Join(h.project, "boxes", "new", "my.box")
	err := h.pack(core.PackageRequest{
		Output: out,
		Include: []core.PackageFile{
			{Source: h.file("readme.txt", "read me"), Dest: "readme.txt"},
			{Source: filepath.Join(h.project, "extra"), Dest: "extra"},
		},
		Info:        h.file("info.json", `{"author":"me"}`),
		Vagrantfile: h.file("box.rb", "Vagrant.configure(\"2\") do |c|\n  c.vm.boot_timeout = 1234\nend\n"),
	})
	if err != nil {
		t.Fatalf("package: %v\n%s", err, h.ui.Text())
	}
	h.nothingLeft()

	// The source is off, without what "up" added, and is otherwise there.
	vm := h.only()
	if vm.state != statePoweroff || len(vm.forwards[1]) != 0 || !slices.Equal(vm.shares, []string{"by-hand"}) {
		t.Errorf("source: state %s, forwards %v, shares %v", vm.state, vm.forwards[1], vm.shares)
	}
	if len(h.vbox.ran("unregistervm")) != 0 || h.guest.halted != 1 {
		t.Errorf("destroyed or not shut down (%d)", h.guest.halted)
	}
	text := h.ui.Text()
	for _, want := range []string{"Exporting VM...", "Compressing package to: " + out, "holds a private key", "by-hand"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}

	got := boxContents(t, out)
	for name, want := range map[string]string{
		"metadata.json": `{"provider":"virtualbox"}`, "info.json": `{"author":"me"}`, "disk.vmdk": "disk",
		"include/readme.txt": "read me", "include/extra/deep/notes.txt": "notes",
		"vagrant_private_key": machineKey,
	} {
		if got[name] != want {
			t.Errorf("%s = %q, want %q", name, got[name], want)
		}
	}
	// What vgo writes is what its reader knows, and as Vagrant writes it.
	read, err := rubyfile.ParseBox(filepath.Join(h.project, "Vagrantfile"), []byte(got["Vagrantfile"]))
	if err != nil || len(read.Configs) != 2 {
		t.Fatalf("the box's Vagrantfile: %v %+v\n%s", err, read, got["Vagrantfile"])
	}

	if _, err := h.run("destroy"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.boxes.Add(t.Context(), box.AddRequest{Sources: []string{out}, Name: "packaged/box"}); err != nil {
		t.Fatalf("box add: %v", err)
	}
	h.write(strings.Replace(packageProject, "test/box", "packaged/box", 1))
	m := h.up()

	cfg := m.Config()
	if cfg.VM.BaseMAC.V != mac || cfg.VM.BootTimeout.V != 1234 {
		t.Errorf("base_mac %q, boot_timeout %d", cfg.VM.BaseMAC.V, cfg.VM.BootTimeout.V)
	}
	login := h.guest.logins[len(h.guest.logins)-1]
	if len(login.PrivateKeyPaths) != 1 || filepath.Base(login.PrivateKeyPaths[0]) != "vagrant_private_key" {
		t.Fatalf("logged in with %v", login.PrivateKeyPaths)
	}
	if data, err := os.ReadFile(login.PrivateKeyPaths[0]); err != nil || string(data) != machineKey {
		t.Errorf("the key of the box: %q %v", data, err)
	}

	// A machine from such a box has no key of its own; a box of it has the same.
	again := filepath.Join(h.project, "again.box")
	if err := h.pack(core.PackageRequest{Output: again}); err != nil {
		t.Fatal(err)
	}
	if got := boxContents(t, again)["vagrant_private_key"]; got != machineKey {
		t.Errorf("second box key = %q", got)
	}
}

func TestPackageWithoutAKeyOfItsOwn(t *testing.T) {
	h := newHarness(t, strings.Replace(packageProject, "end\n", "  c.ssh.username = \"admin\"\nend\n", 1))
	h.addBox()
	h.up()
	out := filepath.Join(h.project, "package.box")
	if err := h.pack(core.PackageRequest{Output: out}); err != nil {
		t.Fatal(err)
	}
	got := boxContents(t, out)
	if _, ok := got["vagrant_private_key"]; ok || strings.Contains(got["Vagrantfile"], "private_key") {
		t.Errorf("a key in %v", got)
	}
	if strings.Contains(h.ui.Text(), "private key") {
		t.Error("warned about a key that is not there")
	}
	if !strings.Contains(h.ui.Text(), `config.ssh.username ("admin")`) {
		t.Errorf("no warning about the login:\n%s", h.ui.Text())
	}
}

// Everything that can be refused is, before the machine is touched.
func TestPackageRefusesBeforeChangingAnything(t *testing.T) {
	h := packagable(t)
	taken := h.file("taken.box", "old")
	out := filepath.Join(h.project, "package.box")
	include := func(source, dest string) core.PackageRequest {
		return core.PackageRequest{Output: out, Include: []core.PackageFile{{Source: source, Dest: dest}}}
	}
	vagrantfile := func(content string) core.PackageRequest {
		return core.PackageRequest{Output: out, Vagrantfile: h.file("v/"+strings.ReplaceAll(t.Name(), "/", "_"), content)}
	}
	a := h.file("a.txt", "a")
	running := h.only()
	before := len(h.vbox.changes())
	for name, c := range map[string]struct {
		req  core.PackageRequest
		want error
	}{
		"output exists":       {core.PackageRequest{Output: taken}, ErrPackageOutputExists},
		"output is directory": {core.PackageRequest{Output: h.project}, ErrPackageOutputDirectory},
		"include missing":     {include(a+".not", "x"), ErrPackageIncludeMissing},
		"include outside":     {include(a, filepath.Join("..", "a.txt")), ErrPackageInclude},
		"include itself":      {include(h.project, "."), ErrPackageInclude},
		"include twice": {core.PackageRequest{Output: out, Include: []core.PackageFile{
			{Source: a, Dest: "a"}, {Source: a, Dest: "A"},
		}}, ErrPackageInclude},
		"info name":    {core.PackageRequest{Output: out, Info: h.file("other.json", "{}")}, ErrPackageInvalidInfo},
		"info content": {core.PackageRequest{Output: out, Info: h.file("i/info.json", "{")}, ErrPackageInvalidInfo},
		"ruby":         {vagrantfile("puts 'x'\n"), ErrPackageVagrantfile},
		"key setting": {vagrantfile("Vagrant.configure(\"2\") do |c|\n  c.vm.provider \"virtualbox\" do |v, o|\n" +
			"    o.ssh.private_key_path = \"k\"\n  end\nend\n"), ErrPackageVagrantfile},
		"no vagrantfile": {core.PackageRequest{Output: out, Vagrantfile: a + ".not"}, ErrPackageIncludeMissing},
	} {
		if err := h.pack(c.req); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	if link := filepath.Join(h.project, "link"); os.Symlink(a, link) == nil {
		if err := h.pack(include(link, "link")); !errors.Is(err, ErrPackageIncludeSymlink) {
			t.Errorf("symlink: %v", err)
		}
	}
	for state, want := range map[string]error{stateSaved: ErrPackageSaved, stateAbortedSaved: ErrPackageSaved} {
		h.vbox.setState(running.id, state)
		if err := h.pack(core.PackageRequest{Output: out}); !errors.Is(err, want) {
			t.Errorf("%s: %v", state, err)
		}
	}
	if after := h.vbox.changes()[before:]; len(after) != 0 {
		t.Errorf("changed: %v", after)
	}
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a box was written: %v", err)
	}
	if data, err := os.ReadFile(taken); err != nil || string(data) != "old" {
		t.Errorf("the old file: %q %v", data, err)
	}
	h.nothingLeft()
}

func TestPackageNeedsAMachine(t *testing.T) {
	h := newHarness(t, packageProject)
	h.addBox()
	if err := h.pack(core.PackageRequest{Output: filepath.Join(h.project, "p.box")}); !errors.Is(err, ErrPackageNotCreated) {
		t.Errorf("error = %v", err)
	}
}

func TestPackageNeedsItPoweredOff(t *testing.T) {
	h := packagable(t)
	h.vbox.setState(h.only().id, "aborted")
	out := filepath.Join(h.project, "p.box")
	if err := h.pack(core.PackageRequest{Output: out}); !errors.Is(err, ErrPackagePowerOff) {
		t.Errorf("error = %v", err)
	}
	if len(h.vbox.ran("export")) != 0 {
		t.Error("exported")
	}
	h.nothingLeft()
}

func TestFailedExportLeavesNoBox(t *testing.T) {
	h := packagable(t)
	h.vbox.vms[0].extra["export_error"] = []string{"VBoxManage: error: VBOX_E_FILE_ERROR"}
	out := filepath.Join(h.project, "p.box")
	err := h.pack(core.PackageRequest{Output: out})
	if err == nil || !strings.Contains(err.Error(), "VBOX_E_FILE_ERROR") {
		t.Fatalf("error = %v", err)
	}
	if n := len(h.vbox.ran("export")); n != 3 {
		t.Errorf("tried %d times", n)
	}
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a box was written: %v", err)
	}
	h.nothingLeft()
}

func TestPackageBaseOnlyExports(t *testing.T) {
	h := newHarness(t, packageProject)
	vm := h.vbox.add("made by hand", statePoweroff, "web,tcp,,8080,,80")
	vm.shares = []string{"work"}
	base := h.machine().Descriptor().PackageBase
	out := filepath.Join(h.project, "base.box")
	for _, name := range []string{"made by hand", "{" + vm.id + "}"} {
		if err := base(t.Context(), name, core.PackageRequest{Output: out}, h.ui); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := boxContents(t, out)
		if !strings.Contains(got["Vagrantfile"], `config.vm.base_mac = "080027000001"`) ||
			strings.Contains(got["Vagrantfile"], "private_key") || got["box.ovf"] == "" {
			t.Errorf("box: %v", got)
		}
		if err := os.Remove(out); err != nil {
			t.Fatal(err)
		}
	}
	for _, line := range h.vbox.changes() {
		if !strings.HasPrefix(line, "export "+vm.id+" ") {
			t.Errorf("changed the machine: %s", line)
		}
	}
	if !slices.Equal(vm.shares, []string{"work"}) || len(vm.forwards[1]) != 1 {
		t.Errorf("shares %v, forwards %v", vm.shares, vm.forwards[1])
	}
	for _, want := range []string{"work", "forwards ports", "holds no private key"} {
		if !strings.Contains(h.ui.Text(), want) {
			t.Errorf("no %q in:\n%s", want, h.ui.Text())
		}
	}
	h.nothingLeft()
}

func TestPackageBaseRefuses(t *testing.T) {
	h := newHarness(t, packageProject)
	h.vbox.add("on", stateRunning)
	h.vbox.add("asleep", stateSaved)
	h.vbox.add("twin", statePoweroff)
	h.vbox.add("twin", statePoweroff)
	base := h.machine().Descriptor().PackageBase
	out := core.PackageRequest{Output: filepath.Join(h.project, "base.box")}
	for name, want := range map[string]error{
		"on": ErrPackageBasePowerOff, "asleep": ErrPackageBasePowerOff,
		"twin": ErrPackageBaseAmbiguous, "nothing": ErrPackageBaseNotFound,
	} {
		if err := base(t.Context(), name, out, h.ui); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}
	if changes := h.vbox.changes(); len(changes) != 0 {
		t.Errorf("changed: %v", changes)
	}
}

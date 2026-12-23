package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process/processtest"
	"github.com/NoobforAl/vgo/internal/state"
)

const (
	ps          = `C:\ps\powershell.exe`
	psPrefix    = ps + " -NoLogo -NoProfile -NonInteractive -Command "
	dockerQuery = "docker version --format " + dockerFormat
)

// fixture is a fake machine with every directory inside a temporary one.
type fixture struct {
	root   string
	env    map[string]string
	free   uint64
	doctor Doctor
	runner *processtest.Fake
}

func newFixture(t *testing.T, goos string) *fixture {
	t.Helper()
	// The temporary directory of macOS is behind a link, which the guards name.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{
		root:   root,
		free:   100 << 30,
		runner: &processtest.Fake{Paths: map[string]string{}, Responses: map[string]processtest.Response{}},
	}
	// Keep discovery away from the real Program Files.
	f.env = map[string]string{"SYSTEMDRIVE": filepath.Join(f.root, "drive")}
	f.doctor = Doctor{
		Runner: f.runner,
		Root:   filepath.Join(f.root, "sys"),
		Platform: platform.Platform{
			OS:          goos,
			Arch:        "amd64",
			LookupEnv:   func(k string) (string, bool) { v, ok := f.env[k]; return v, ok },
			UserHomeDir: func() (string, error) { return filepath.Join(f.root, "user"), nil },
			Getwd:       func() (string, error) { return f.root, nil },
			DiskFree:    func(string) (uint64, error) { return f.free, nil },
			IsAdmin:     func() (bool, error) { return false, nil },
		},
	}
	return f
}

func (f *fixture) respond(line string, r processtest.Response) { f.runner.Responses[line] = r }

func (f *fixture) program(name, path string) { f.runner.Paths[name] = path }

func (f *fixture) file(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(f.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// windows sets up PowerShell with the given answers.
func (f *fixture) windows(virt, hyperv string) {
	f.program("powershell", ps)
	f.respond(psPrefix+versionScript, processtest.Response{Stdout: "5.1.26100.1\r\n"})
	f.respond(psPrefix+virtScript, processtest.Response{Stdout: virt + "\r\n"})
	f.respond(psPrefix+hypervScript, processtest.Response{Stdout: hyperv + "\r\n"})
}

func (f *fixture) vbox(path, version string) {
	f.program("VBoxManage", path)
	f.respond(path+" --version", processtest.Response{Stdout: version + "\n"})
}

func (f *fixture) docker(server processtest.Response) {
	f.program("docker", "docker")
	f.respond("docker --version", processtest.Response{Stdout: "Docker version 29.0.0\n"})
	f.respond(dockerQuery, server)
}

func (f *fixture) run() map[string]Result {
	out := map[string]Result{}
	for _, r := range f.doctor.Run(context.Background()) {
		out[r.ID] = r
	}
	return out
}

func expect(t *testing.T, got map[string]Result, id string, status Status, contains string) {
	t.Helper()
	r, ok := got[id]
	if !ok {
		t.Errorf("%s: no result", id)
		return
	}
	if r.Status != status || !strings.Contains(r.Message, contains) {
		t.Errorf("%s: got %s %q, want %s containing %q", id, r.Status, r.Message, status, contains)
	}
}

func TestHealthyWindows(t *testing.T) {
	f := newFixture(t, "windows")
	f.windows("False,True", "absent")
	f.vbox(`C:\vbox\VBoxManage.exe`, "7.1.4r165100")
	f.docker(processtest.Response{Stdout: "29.0.0\n"})
	f.program("ssh", "ssh")
	f.respond("ssh -V", processtest.Response{Stderr: "OpenSSH_for_Windows_9.5p1\r\n"})
	f.program("rsync", "rsync")
	f.respond("rsync --version", processtest.Response{Stdout: "rsync  version 3.4.1\nmore\n"})
	f.program("go", "go")
	f.respond("go version", processtest.Response{Stdout: "go version go1.26.0 windows/amd64\n"})

	results := f.doctor.Run(context.Background())
	seen := map[string]bool{}
	for _, r := range results {
		seen[r.ID] = true
		want := OK
		if r.ID == "project-config" || r.ID == "libvirt" {
			want = Skip
		}
		if r.Status != want {
			t.Errorf("%s: %s %q", r.ID, r.Status, r.Message)
		}
	}
	if len(seen) != len(results) || len(results) != 16 {
		t.Errorf("got %d results with %d distinct ids, want 16", len(results), len(seen))
	}
	for _, c := range f.runner.Calls() {
		if c.Path == "go" && (len(c.Env) != 1 || c.Env[0] != "GOTOOLCHAIN=local") {
			t.Errorf("go must not fetch a toolchain: env %v", c.Env)
		}
	}
}

func TestBareMachine(t *testing.T) {
	for _, goos := range []string{"windows", "linux"} {
		t.Run(goos, func(t *testing.T) {
			f := newFixture(t, goos)
			if goos == "windows" {
				f.windows("False,True", "absent")
			}
			got := f.run()
			expect(t, got, "virtualbox", Warn, "not found")
			expect(t, got, "docker-cli", Warn, "not found")
			expect(t, got, "docker-daemon", Skip, "CLI")
			expect(t, got, "ssh", Warn, "not found")
			expect(t, got, "rsync", Warn, "not found")
			expect(t, got, "go", Warn, "not found")
			expect(t, got, "provider", Fail, "no usable provider")
			expect(t, got, "project-config", Skip, "no Vagrantfile")
			wantFix := goos == "windows"
			for _, id := range []string{"virtualbox", "docker-cli", "ssh"} {
				if strings.Contains(got[id].Fix, "vgo install") != wantFix {
					t.Errorf("%s: fix %q", id, got[id].Fix)
				}
			}
			if goos == "linux" {
				expect(t, got, "powershell", Skip, "Windows")
				expect(t, got, "hyperv", Skip, "Windows")
			}
		})
	}
}

func TestNoPowerShellIsUnknownNotOK(t *testing.T) {
	f := newFixture(t, "windows")
	got := f.run()
	expect(t, got, "powershell", Warn, "not found")
	expect(t, got, "virtualization", Skip, "PowerShell")
	expect(t, got, "hyperv", Skip, "PowerShell")
	expect(t, got, "provider", Warn, "could not confirm")
}

func TestOldPowerShell(t *testing.T) {
	f := newFixture(t, "windows")
	f.windows("False,True", "absent")
	f.respond(psPrefix+versionScript, processtest.Response{Stdout: "2.0\n"})
	expect(t, f.run(), "powershell", Warn, "too old")
}

func TestWindowsVirtualization(t *testing.T) {
	tests := []struct {
		answer   processtest.Response
		status   Status
		contains string
	}{
		{processtest.Response{Stdout: "True,False"}, OK, "hypervisor is running"},
		{processtest.Response{Stdout: "False,True"}, OK, "enabled"},
		{processtest.Response{Stdout: "False,False"}, Warn, "disabled"},
		{processtest.Response{Stdout: "False,"}, Skip, "did not say"},
		{processtest.Response{Stdout: ""}, Skip, "did not say"},
		{processtest.Response{ExitCode: 1, Stderr: "access denied\nat line 1"}, Skip, "access denied"},
		{processtest.Response{Err: context.DeadlineExceeded}, Skip, "timed out"},
	}
	for _, tt := range tests {
		f := newFixture(t, "windows")
		f.windows("", "absent")
		f.respond(psPrefix+virtScript, tt.answer)
		expect(t, f.run(), "virtualization", tt.status, tt.contains)
	}
}

func TestDisabledVirtualizationLeavesNoVMProvider(t *testing.T) {
	f := newFixture(t, "windows")
	f.windows("False,False", "absent")
	f.vbox("VBoxManage", "7.1.4")
	got := f.run()
	expect(t, got, "provider", Fail, "no usable provider")
	if !strings.Contains(got["provider"].Fix, "enable CPU virtualisation") {
		t.Errorf("fix: %q", got["provider"].Fix)
	}

	f.docker(processtest.Response{Stdout: "29.0.0"})
	expect(t, f.run(), "provider", OK, "docker")
}

func TestLinuxVirtualization(t *testing.T) {
	tests := []struct {
		name, cpuinfo string
		kvm           bool
		status        Status
		contains      string
	}{
		{"intel", "model name\t: x\nflags\t\t: fpu vmx sse\n", true, OK, "enabled"},
		{"amd", "flags : svm\n", true, OK, "enabled"},
		{"no kvm", "flags : vmx\n", false, Warn, "/dev/kvm"},
		{"no flag", "flags : fpu sse\n", true, Warn, "does not report"},
		{"no flags line", "model name : x\n", true, Skip, "no CPU flags"},
		{"unreadable", "", false, Skip, "could not be checked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, "linux")
			if tt.cpuinfo != "" {
				f.file(t, "sys/proc/cpuinfo", tt.cpuinfo)
			}
			if tt.kvm {
				f.file(t, "sys/dev/kvm", "")
			}
			expect(t, f.run(), "virtualization", tt.status, tt.contains)
		})
	}

	f := newFixture(t, "linux")
	f.doctor.Platform.Arch = "arm64"
	expect(t, f.run(), "virtualization", Skip, "arm64")
}

func TestDarwinVirtualization(t *testing.T) {
	for answer, want := range map[string]Status{"1": OK, "0": Warn, "?": Skip} {
		f := newFixture(t, "darwin")
		f.respond("sysctl -n kern.hv_support", processtest.Response{Stdout: answer + "\n"})
		expect(t, f.run(), "virtualization", want, "")
	}
}

func TestHost(t *testing.T) {
	f := newFixture(t, "plan9")
	got := f.run()
	expect(t, got, "host", Warn, "plan9/amd64")
	expect(t, got, "virtualization", Skip, "plan9")
}

func TestVirtualBoxVersions(t *testing.T) {
	tests := []struct {
		output   string
		status   Status
		contains string
		provider Status
	}{
		{"4.1.8r1234", OK, "4.1.8 at", OK},
		{"4.1.8r1234_OSE", OK, "4.1.8 at", OK},
		{"4.1.8_MacPortsr1234", OK, "4.1.8 at", OK},
		{"WARNING: something\n7.2.0r1", OK, "7.2.0 at", OK},
		{"4.2.14r86644", Warn, "broken", Fail},
		{"3.2.0", Warn, "not supported", Fail},
		{"8.0.0", Warn, "not supported", Fail},
		{"WARNING: The vboxdrv kernel module is not loaded.\n", Warn, "kernel module", Fail},
		{"WARNING: Please install the dkms package.\n", Warn, "incomplete", Fail},
		{"", Warn, "did not report a version", Warn},
	}
	for _, tt := range tests {
		f := newFixture(t, "linux")
		f.vbox("/usr/bin/VBoxManage", tt.output)
		got := f.run()
		expect(t, got, "virtualbox", tt.status, tt.contains)
		expect(t, got, "provider", tt.provider, "")
	}
}

func TestVirtualBoxRunErrors(t *testing.T) {
	f := newFixture(t, "linux")
	f.program("VBoxManage", "vb")
	f.respond("vb --version", processtest.Response{Err: errors.New("boom")})
	got := f.run()
	expect(t, got, "virtualbox", Warn, "boom")
	expect(t, got, "provider", Warn, "could not confirm")

	f.respond("vb --version", processtest.Response{Stdout: "7.1.0", ExitCode: 2})
	expect(t, f.run(), "virtualbox", Warn, "exit status 2")
}

func TestVirtualBoxDiscovery(t *testing.T) {
	tests := []struct {
		name string
		env  string // variable to set
		dir  string // directory below the fixture holding VBoxManage.exe
		list bool   // put a missing directory first, separated by ";"
	}{
		{name: "install path", env: "VBOX_INSTALL_PATH", dir: "a"},
		{name: "msi list", env: "VBOX_MSI_INSTALL_PATH", dir: "b", list: true},
		{name: "system drive", dir: "drive/Program Files/Oracle/VirtualBox"},
		{name: "system drive x86", dir: "drive/Program Files (x86)/Oracle/VirtualBox"},
		{name: "program files", env: "PROGRAMFILES", dir: "pf/Oracle/VirtualBox"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, "windows")
			path := f.file(t, tt.dir+"/VBoxManage.exe", "")
			switch {
			case tt.env == "PROGRAMFILES":
				f.env[tt.env] = filepath.Join(f.root, "pf")
			case tt.env != "":
				value := filepath.Dir(path) + string(filepath.Separator)
				if tt.list {
					value = filepath.Join(f.root, "missing") + ";" + value
				}
				f.env[tt.env] = value
			}
			if got := f.doctor.findVBoxManage(); filepath.Clean(got) != path {
				t.Errorf("found %q, want %q", got, path)
			}
		})
	}

	f := newFixture(t, "linux")
	f.env["VBOX_INSTALL_PATH"] = filepath.Dir(f.file(t, "a/VBoxManage.exe", ""))
	if got := f.doctor.findVBoxManage(); got != "" {
		t.Errorf("linux must only search PATH, found %q", got)
	}
}

func TestHyperV(t *testing.T) {
	tests := []struct {
		name, virt, hyperv string
		vbox               bool
		status             Status
		contains           string
	}{
		{"running", "True,False", "Running", false, OK, "enabled"},
		{"running with virtualbox", "True,False", "Running", true, Warn, "slow VirtualBox"},
		{"stopped", "True,False", "Stopped", false, Warn, "stopped"},
		{"other hypervisor", "True,False", "absent", true, Warn, "WSL2"},
		{"absent", "False,True", "absent", true, OK, "not enabled"},
		{"no answer", "False,True", "", false, Skip, "could not be checked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, "windows")
			f.windows(tt.virt, tt.hyperv)
			if tt.vbox {
				f.vbox("VBoxManage", "7.1.4")
			}
			expect(t, f.run(), "hyperv", tt.status, tt.contains)
		})
	}

	f := newFixture(t, "windows")
	f.windows("True,False", "Running")
	expect(t, f.run(), "provider", OK, "hyperv")
}

func TestLibvirt(t *testing.T) {
	const query = "/usr/bin/virsh --quiet --connect qemu:///system uri"
	f := newFixture(t, "linux")
	expect(t, f.run(), "libvirt", Skip, "virsh was not found")
	f.program("virsh", "/usr/bin/virsh")
	f.respond(query, processtest.Response{Stderr: "error: Permission denied", ExitCode: 1})
	expect(t, f.run(), "libvirt", Warn, "does not answer")
	f.respond(query, processtest.Response{Stdout: "qemu:///system\n"})
	got := f.run()
	expect(t, got, "libvirt", OK, "qemu:///system")
	expect(t, got, "provider", OK, "libvirt")
	expect(t, newFixture(t, "windows").run(), "libvirt", Skip, "only on Linux")
}

func TestDocker(t *testing.T) {
	tests := []struct {
		answer   processtest.Response
		status   Status
		contains string
		provider Status
	}{
		{processtest.Response{Stdout: "29.0.0\n"}, OK, "29.0.0", OK},
		{processtest.Response{ExitCode: 1, Stderr: "permission denied\n"}, Warn, "permission denied", Fail},
		{processtest.Response{Stdout: ""}, Warn, "did not answer", Fail},
		{processtest.Response{Err: context.DeadlineExceeded}, Warn, "timed out", Warn},
	}
	for _, tt := range tests {
		f := newFixture(t, "linux")
		f.docker(tt.answer)
		got := f.run()
		expect(t, got, "docker-cli", OK, "Docker version")
		expect(t, got, "docker-daemon", tt.status, tt.contains)
		expect(t, got, "provider", tt.provider, "")
	}
}

func TestBrokenPrograms(t *testing.T) {
	f := newFixture(t, "linux")
	for _, name := range []string{"docker", "ssh", "rsync", "go"} {
		f.program(name, name)
	}
	f.respond("docker --version", processtest.Response{ExitCode: 1})
	f.respond(dockerQuery, processtest.Response{ExitCode: 1})
	f.respond("ssh -V", processtest.Response{ExitCode: 255, Stderr: "bad"})
	f.respond("rsync --version", processtest.Response{Err: errors.New("boom")})
	f.respond("go version", processtest.Response{ExitCode: 1})
	got := f.run()
	for _, id := range []string{"docker-cli", "ssh", "rsync", "go"} {
		expect(t, got, id, Warn, "")
	}
}

func TestDiskSpace(t *testing.T) {
	f := newFixture(t, "linux")
	f.free = 9 << 30
	expect(t, f.run(), "disk-space", Warn, "less than 10 GiB")
	f.free = 10 << 30
	expect(t, f.run(), "disk-space", OK, "10.0 GiB")
	f.doctor.Platform.DiskFree = func(string) (uint64, error) { return 0, errors.New("nope") }
	expect(t, f.run(), "disk-space", Skip, "nope")
}

func TestHomeDirectoryGuard(t *testing.T) {
	for _, goos := range []string{"windows", "linux"} {
		t.Run(goos, func(t *testing.T) {
			f := newFixture(t, goos)
			expect(t, f.run(), "home-directory", OK, "absent")

			home := filepath.Join(f.root, "vagrant.d")
			f.file(t, "vagrant.d/setup_version", "1.5")
			f.env["VAGRANT_HOME"] = home
			got := f.run()
			expect(t, got, "home-directory", Fail, "from VAGRANT_HOME) is Vagrant state")
			if !strings.Contains(got["home-directory"].Fix, "VGO_HOME") {
				t.Errorf("fix: %q", got["home-directory"].Fix)
			}
		})
	}
}

func TestProjectStateGuard(t *testing.T) {
	f := newFixture(t, "linux")
	expect(t, f.run(), "project-state", OK, "absent")

	f.file(t, ".vgo/stray", "")
	expect(t, f.run(), "project-state", Fail, "not marked")

	f.file(t, ".vgo/"+state.MarkerName, "{}")
	expect(t, f.run(), "project-state", OK, "owned by vgo")

	// A relative VAGRANT_CWD is taken from the working directory.
	f.file(t, "project/.vgo", "")
	f.env["VAGRANT_CWD"] = "project"
	expect(t, f.run(), "project-state", Fail, "not a directory")
	f.env["VAGRANT_CWD"] = filepath.Join(f.root, "project")
	expect(t, f.run(), "project-state", Fail, "not a directory")

	f.env["VAGRANT_CWD"] = "missing"
	expect(t, f.run(), "project-state", Warn, "is not a directory")

	delete(f.env, "VAGRANT_CWD")
	f.file(t, "old/rgloader/loader.rb", "")
	f.env["VAGRANT_DOTFILE_PATH"] = "old"
	expect(t, f.run(), "project-state", Fail, "from VAGRANT_DOTFILE_PATH) is Vagrant state")
	f.env["VGO_DOTFILE_PATH"] = filepath.Join(f.root, "new")
	expect(t, f.run(), "project-state", OK, "from VGO_DOTFILE_PATH")
}

func TestProjectConfig(t *testing.T) {
	file := func(body string) string {
		return "Vagrant.configure(\"2\") do |c|\n" + body + "\nend\n"
	}
	tests := []struct {
		name, vagrantfile string
		status            Status
		contains          string
	}{
		{"valid", file(`c.vm.box = "a"`), OK, "is valid"},
		{"warning", file("c.vm.box = \"a\"\nc.vm.provider \"parallels\" do |p|\n  p.memory = 1\nend"), Warn, "1 warning(s)"},
		{"invalid", file("c.vm.box = \"a\"\nc.vm.hostname = \"bad name\""), Fail, "1 error(s)"},
		{"unreadable", file(`c.vm.colour = "a"`), Fail, "cannot be loaded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, "linux")
			if err := os.WriteFile(filepath.Join(f.root, "Vagrantfile"), []byte(tt.vagrantfile), 0o600); err != nil {
				t.Fatal(err)
			}
			got := map[string]Result{}
			for _, r := range f.run() {
				got[r.ID] = r
			}
			expect(t, got, "project-config", tt.status, tt.contains)
		})
	}
}

//go:build integration && linux

package integration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const libvirtBoxName = "vgo-test/alpine-libvirt"

func virsh(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "virsh", append([]string{"--quiet", "--connect", "qemu:///system"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("virsh %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// libvirtHas lists every machine, network and volume.
func libvirtHas(t *testing.T) string {
	t.Helper()
	return virsh(t, "list", "--all", "--name") + virsh(t, "net-list", "--all", "--name") + virsh(t, "vol-list", "default")
}

// startLibvirt builds vgo and prepares a project with the libvirt test box and
// these lines in its Vagrantfile. QEMU emulates the machine, which needs no KVM.
// What libvirt has at the end must be what it had before.
func startLibvirt(t *testing.T, lines string) *run {
	t.Helper()
	box := os.Getenv("VGO_TEST_LIBVIRT_BOX")
	if box == "" {
		t.Skip("VGO_TEST_LIBVIRT_BOX names no box file")
	}
	if _, err := exec.LookPath("virsh"); err != nil {
		t.Skip("libvirt is not installed")
	}
	before := libvirtHas(t)
	root := t.TempDir()
	r := &run{t: t, binary: buildBinary(t), project: filepath.Join(root, "vgoit")}
	if err := os.Mkdir(r.project, 0o700); err != nil {
		t.Fatal(err)
	}
	r.env = append(os.Environ(), "VGO_HOME="+filepath.Join(root, "home"), "VAGRANT_LOG=")
	r.ok("box", "add", "--name", libvirtBoxName, box)
	r.boxVagrantfile(libvirtBoxName, `  config.vm.boot_timeout = 1200
  config.vm.provider "libvirt" do |l|
    l.driver = "qemu"
    l.memory = 384
  end
`+lines)
	t.Cleanup(func() {
		if out, err := r.vgo("destroy", "--force"); err != nil {
			t.Errorf("clean up: %v\n%s", err, out)
		}
		if after := libvirtHas(t); after != before {
			t.Errorf("libvirt has something else than before:\nbefore\n%s\nafter\n%s", before, after)
		}
	})
	return r
}

func (r *run) file(name, text string) {
	r.t.Helper()
	path := filepath.Join(r.project, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// eventually runs a command in the machine until its output is this.
func (r *run) eventually(command, want string) {
	r.t.Helper()
	got := ""
	for range 20 {
		// The command may fail until what it looks for is there.
		out, _ := r.vgo("ssh", "-c", command)
		if got = strings.TrimSpace(out); got == want {
			return
		}
		time.Sleep(2 * time.Second)
	}
	r.t.Errorf("%s: %q, want %q", command, got, want)
}

func TestLibvirtLifecycle(t *testing.T) {
	r := startLibvirt(t, `  config.vm.hostname = "web"
  config.vm.synced_folder ".", "/vagrant", type: "rsync", rsync__exclude: ["secret/"]
  config.vm.provision "shell", inline: "echo ran as $(id -un) >> /home/vagrant/shell"
  config.vm.provision "play", type: "ansible", run: "never" do |a|
    a.playbook = "play.yml"
    a.extra_vars = { word: "two words" }
  end
`)
	r.file("play.yml", `- hosts: all
  gather_facts: false
  become: true
  tasks:
    - raw: echo "{{ word }} $(id -un)" > /home/vagrant/ansible
`)
	r.file("a file", "one")
	r.file("secret/key", "x")

	r.ok("up")
	expect(t, r.ok("status"), "running (libvirt)")
	r.eventually("hostname; cat ~/shell; cat '/vagrant/a file'", "web\nran as root\none")
	if out := r.ok("ssh", "-c", "ls -A /vagrant"); strings.Contains(out, "secret") || strings.Contains(out, ".vgo") {
		t.Errorf("rsync copied what is excluded: %s", out)
	}

	r.file("a file", "two")
	r.ok("rsync")
	r.eventually("cat '/vagrant/a file'", "two")
	r.rsyncAuto()

	// From this computer, over the address and the key of the machine.
	r.ok("provision", "--provision-with", "play")
	r.eventually("cat ~/ansible", "two words root")

	r.ok("ssh", "-c", "echo old > ~/state && sync")
	r.ok("snapshot", "save", "before")
	expect(t, r.ok("snapshot", "list"), "before")
	r.ok("ssh", "-c", "echo new > ~/state && sync")
	r.eventually("cat ~/state", "new")
	r.ok("snapshot", "restore", "before")
	r.eventually("cat ~/state", "old")

	r.ok("suspend")
	expect(t, r.ok("status"), "saved (libvirt)")
	r.ok("resume")
	r.eventually("cat ~/state", "old")

	started := time.Now()
	r.ok("halt")
	if took := time.Since(started); took > time.Minute {
		t.Errorf("halt took %s", took)
	}
	expect(t, r.ok("status"), "shut")
	r.ok("up")
	r.eventually("cat ~/shell", "ran as root")
	r.ok("reload")
	r.ok("snapshot", "delete", "before")
	r.ok("destroy", "--force")
	expect(t, r.ok("status"), "not created")
}

// rsyncAuto checks that "rsync-auto" copies a change, a new file and a removal,
// and ends when it is interrupted.
func (r *run) rsyncAuto() {
	r.t.Helper()
	cmd := exec.Command(r.binary, "rsync-auto")
	var out strings.Builder
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = r.project, r.env, &out, &out
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	time.Sleep(10 * time.Second)
	r.file("a file", "three")
	r.file("new/deep/file", "four")
	r.eventually("cat '/vagrant/a file' /vagrant/new/deep/file", "threefour")
	if err := os.RemoveAll(filepath.Join(r.project, "new")); err != nil {
		r.t.Fatal(err)
	}
	r.eventually("ls /vagrant/new 2>/dev/null || echo gone", "gone")
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		r.t.Error(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err := <-ended:
		r.t.Logf("rsync-auto ended: %v\n%s", err, out.String())
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		<-ended
		r.t.Errorf("rsync-auto did not end when it was interrupted\n%s", out.String())
	}
}

func TestLibvirtPrivateNetwork(t *testing.T) {
	r := startLibvirt(t, `  config.vm.synced_folder ".", "/vagrant", disabled: true
  config.vm.define("a") { |c| c.vm.network "private_network", ip: "10.77.0.10" }
  config.vm.define("b") { |c| c.vm.network "private_network", ip: "10.77.0.11" }
`)
	r.ok("up")
	expect(t, r.ok("ssh", "a", "-c", "ping -c 3 10.77.0.11"), " 0% packet loss")
	expect(t, r.ok("ssh", "b", "-c", "ping -c 3 10.77.0.10"), " 0% packet loss")
	if n := len(regexp.MustCompile(`(?m)^\s*vgo-box-`).FindAllString(virsh(t, "vol-list", "default"), -1)); n != 1 {
		t.Errorf("%d copies of the box in the pool, want one that both use", n)
	}
	r.ok("destroy", "--force", "a")
	expect(t, r.ok("ssh", "b", "-c", "hostname && echo still here"), "still here")
}

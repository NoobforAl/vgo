//go:build integration

// Package integration runs the vgo program against the real VirtualBox of this
// computer. It creates, starts and removes a virtual machine, so it only runs
// when asked: make integration.
package integration

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
)

const boxName = "vgo-test/alpine"

type run struct {
	t       *testing.T
	binary  string
	project string
	env     []string
}

func (r *run) vgo(args ...string) (string, error) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.binary, withAnyDisk(args)...)
	cmd.Dir, cmd.Env = r.project, r.env
	log := &timedLog{started: time.Now()}
	cmd.Stdout, cmd.Stderr = log, log
	err := cmd.Run()
	r.t.Logf("$ vgo %s  (%s, at %s)\n%s", strings.Join(args, " "), time.Since(log.started).Round(time.Second),
		log.started.Format(time.TimeOnly), log.timed.String())
	return log.out.String(), err
}

// withAnyDisk lets machines start on a computer with less free space than their
// disks could grow to, which the tests never fill.
func withAnyDisk(args []string) []string {
	if args[0] != "up" && args[0] != "init" {
		return args
	}
	return slices.Insert(slices.Clone(args), 1, "--ignore-disk-space")
}

// timedLog keeps output twice: as it came, and with the seconds since the start
// before each line, so that the log of a test shows where the time went. As
// Stdout and Stderr of one command it is written to by one goroutine.
type timedLog struct {
	started    time.Time
	out, timed strings.Builder
	inLine     bool
}

func (l *timedLog) Write(p []byte) (int, error) {
	l.out.Write(p)
	for line := range strings.Lines(string(p)) {
		if !l.inLine {
			fmt.Fprintf(&l.timed, "%6.1fs  ", time.Since(l.started).Seconds())
		}
		l.timed.WriteString(line)
		l.inLine = !strings.HasSuffix(line, "\n")
	}
	return len(p), nil
}

func (r *run) ok(args ...string) string {
	r.t.Helper()
	out, err := r.vgo(args...)
	if err != nil {
		r.t.Fatalf("vgo %s: %v", strings.Join(args, " "), err)
	}
	return out
}

func expect(t *testing.T, out, part string) {
	t.Helper()
	if !strings.Contains(out, part) {
		t.Errorf("the output does not contain %q", part)
	}
}

// machines returns the virtual machines VirtualBox knows, sorted.
func machines(t *testing.T, vboxmanage string) []string {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), vboxmanage, "list", "vms").Output()
	if err != nil {
		t.Fatalf("list the virtual machines: %v", err)
	}
	lines := strings.Fields(strings.ReplaceAll(strings.TrimSpace(string(out)), "\r", ""))
	slices.Sort(lines)
	return lines
}

func findVBoxManage(t *testing.T) string {
	t.Helper()
	if path := driver.Find(process.Exec{}, platform.Host(), nil); path != "" {
		return path
	}
	t.Skip("VirtualBox is not installed")
	return ""
}

// start builds vgo and prepares a project with the test box. The machine is
// destroyed when the test ends, and the list of virtual machines must be what
// it was.
func start(t *testing.T) (*run, string) {
	box := os.Getenv("VGO_TEST_BOX")
	if box == "" {
		box = filepath.Join("..", "..", "testboxes", "generic-alpine319-4.3.12", "virtualbox-amd64.box")
	}
	return startWith(t, box, boxName)
}

// startWith is start with another box file, added under the name.
func startWith(t *testing.T, box, name string) (*run, string) {
	box, err := filepath.Abs(box)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(box); err != nil {
		t.Skipf("no test box: %v", err)
	}
	vboxmanage := findVBoxManage(t)
	before := machines(t, vboxmanage)

	root := t.TempDir()
	r := &run{t: t, binary: filepath.Join(root, "vgo.exe"), project: filepath.Join(root, "vgoit")}
	build := exec.CommandContext(context.Background(), "go", "build", "-o", r.binary, "../../cmd/vgo")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build vgo: %v\n%s", err, out)
	}
	if err := os.Mkdir(r.project, 0o700); err != nil {
		t.Fatal(err)
	}
	r.env = append(os.Environ(), "VGO_HOME="+filepath.Join(root, "home"), "VAGRANT_LOG=")

	r.ok("box", "add", "--name", name, box)
	r.ok("init", name)
	r.ok("validate")
	expect(t, r.ok("status"), "not created")

	t.Cleanup(func() {
		// Also after a failure. A destroy of nothing does no harm.
		if out, err := r.vgo("destroy", "--force"); err != nil {
			t.Errorf("clean up: %v\n%s", err, out)
		}
		if after := machines(t, vboxmanage); !slices.Equal(before, after) {
			t.Errorf("the virtual machines changed:\nbefore %v\nafter  %v", before, after)
		}
	})
	return r, vboxmanage
}

func TestVirtualBoxLifecycle(t *testing.T) {
	r, _ := start(t)

	r.ok("up")
	expect(t, r.ok("status"), "running")
	expect(t, r.ok("ssh", "-c", "cat /etc/alpine-release"), "3.19")
	expect(t, r.ok("ssh", "-c", "id -un"), "vagrant")
	expect(t, r.ok("ssh-config"), "Port ")
	// The machine has its own key now; the public insecure one must not work.
	expect(t, r.ok("ssh", "-c", "grep -c . ~/.ssh/authorized_keys"), "1")
	r.ok("up")
	// Without a terminal nobody can say yes, so the box in use must stay.
	_, _ = r.vgo("box", "remove", boxName)
	expect(t, r.ok("box", "list"), boxName)

	r.ok("halt")
	expect(t, r.ok("status"), "poweroff")
	r.ok("up")
	expect(t, r.ok("ssh", "-c", "echo again"), "again")

	r.ok("destroy", "--force")
	expect(t, r.ok("status"), "not created")
}

// hostNetworks describes the host-only interfaces and DHCP servers of the
// computer, which belong to its user.
func hostNetworks(t *testing.T, vboxmanage string) string {
	t.Helper()
	list := func(what string) string {
		out, err := exec.CommandContext(context.Background(), vboxmanage, "list", what).Output()
		if err != nil {
			t.Fatalf("list %s: %v", what, err)
		}
		return strings.ReplaceAll(string(out), "\r", "")
	}
	var interfaces []string
	for line := range strings.Lines(list("hostonlyifs")) {
		for _, field := range []string{"Name:", "IPAddress:", "NetworkMask:", "DHCP:"} {
			if strings.HasPrefix(line, field) {
				interfaces = append(interfaces, line)
			}
		}
	}
	return strings.Join(interfaces, "") + list("dhcpservers")
}

// The address is below the range of VirtualBox's default DHCP server.
const privateAddress = "192.168.56.77"

const configured = `vm {
  box      = "vgo-test/alpine"
  hostname = "vgoit"

  network "private_network" {
    ip = "` + privateAddress + `"
  }

  # The test box turns this folder off in its own Vagrantfile.
  synced_folder "." {
    target   = "/vagrant"
    disabled = false
  }

  provision "shell" {
    inline     = "echo provisioned >> /home/vagrant/runs"
    privileged = false
  }

  provision "file" {
    source      = "payload.txt"
    destination = "/home/vagrant/payload.txt"
  }
}
`

// wsaeacces is what Windows answers when a firewall forbids a connection.
const wsaeacces = syscall.Errno(10013)

// answers checks that the host reaches the guest on the private network. A
// firewall on this computer can forbid it, which is reported as skipped: it
// shows nothing about the network either way.
func answers(t *testing.T, address string) {
	t.Helper()
	t.Run("host reaches the private network", func(t *testing.T) {
		dialer := net.Dialer{Timeout: 10 * time.Second}
		conn, err := dialer.DialContext(context.Background(), "tcp", address)
		if errors.Is(err, wsaeacces) {
			t.Skipf("not checked, this computer forbids the connection: %v", err)
		}
		if err != nil {
			t.Fatalf("the private network does not answer: %v", err)
		}
		_ = conn.Close()
	})
}

func TestVirtualBoxConfiguration(t *testing.T) {
	r, vboxmanage := start(t)
	before := hostNetworks(t, vboxmanage)
	t.Cleanup(func() {
		if after := hostNetworks(t, vboxmanage); before != after {
			t.Errorf("the host networks changed:\nbefore\n%s\nafter\n%s", before, after)
		}
	})
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(r.project, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("Vagrantfile.hcl", configured)
	write("payload.txt", "sent-from-the-host\n")
	guest := func(line string) string {
		t.Helper()
		return r.ok("ssh", "-c", line)
	}
	// What must hold after every boot.
	booted := func() {
		t.Helper()
		expect(t, guest("hostname"), "vgoit")
		expect(t, guest("cat /vagrant/payload.txt"), "sent-from-the-host")
		expect(t, guest("ip -4 addr show"), privateAddress)
		answers(t, net.JoinHostPort(privateAddress, "22"))
	}

	r.ok("validate")
	r.ok("up")
	booted()
	expect(t, guest("cat /home/vagrant/payload.txt"), "sent-from-the-host")
	expect(t, guest("echo runs=$(grep -c . /home/vagrant/runs)"), "runs=1")

	guest("echo written-in-the-guest > /vagrant/guest.txt")
	data, err := os.ReadFile(filepath.Join(r.project, "guest.txt"))
	if err != nil {
		t.Errorf("the file written in the shared folder: %v", err)
	}
	expect(t, string(data), "written-in-the-guest")

	r.ok("provision")
	expect(t, guest("echo runs=$(grep -c . /home/vagrant/runs)"), "runs=2")
	r.ok("upload", "payload.txt", "/home/vagrant/uploaded.txt")
	expect(t, guest("cat /home/vagrant/uploaded.txt"), "sent-from-the-host")

	r.ok("halt")
	r.ok("up")
	booted()
	// A provisioned machine is not provisioned again by up.
	expect(t, guest("echo runs=$(grep -c . /home/vagrant/runs)"), "runs=2")

	r.ok("destroy", "--force")
	expect(t, r.ok("status"), "not created")
}

const twoMachines = `vm {
  box = "vgo-test/alpine"

  # The test box turns this folder off in its own Vagrantfile.
  synced_folder "." {
    target   = "/vagrant"
    disabled = false
  }

  provider "virtualbox" {
    memory = 512
    cpus   = 1
  }

  provision "shell" {
    inline = "hostname > /vagrant/from-$(hostname)"
  }
}

machine "web" {
  vm {
    hostname = "web"

    network "private_network" {
      ip = "` + privateAddress + `"
    }
  }
}

machine "db" {
  vm {
    hostname = "db"

    network "private_network" {
      ip = "` + secondAddress + `"
    }
  }
}
`

const secondAddress = "192.168.56.78"

// The two machines reach each other on the private network, which no firewall
// of the host takes part in.
func TestVirtualBoxTwoMachines(t *testing.T) {
	r, vboxmanage := start(t)
	before := hostNetworks(t, vboxmanage)
	t.Cleanup(func() {
		if after := hostNetworks(t, vboxmanage); before != after {
			t.Errorf("the host networks changed:\nbefore\n%s\nafter\n%s", before, after)
		}
	})
	if err := os.WriteFile(filepath.Join(r.project, "Vagrantfile.hcl"), []byte(twoMachines), 0o600); err != nil {
		t.Fatal(err)
	}

	r.ok("up")
	// The disks belong in VirtualBox's machine folder, not beside the project.
	disks, err := filepath.Glob(filepath.Join(r.project, "*.vmdk"))
	if err != nil || len(disks) != 0 {
		t.Errorf("disks in the project directory: %q, %v", disks, err)
	}
	expect(t, r.ok("ssh", "web", "-c", "ping -c 3 -W 2 "+secondAddress), " 0% packet loss")
	expect(t, r.ok("ssh", "db", "-c", "ping -c 3 -W 2 "+privateAddress), " 0% packet loss")
	// Each provisioned machine wrote into the folder both share with the host.
	expect(t, r.ok("ssh", "web", "-c", "cat /vagrant/from-db"), "db")
	expect(t, r.ok("ssh", "db", "-c", "cat /vagrant/from-web"), "web")

	r.ok("destroy", "--force")
	expect(t, r.ok("status"), "not created")
}

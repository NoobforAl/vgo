//go:build integration

// The guest tests run what vgo does inside a machine in containers of many Linux
// distributions, straight from internal/guest: there is no SSH, and a container
// is not a whole system. An image that is not here is pulled and removed again.
//
//	go test -tags integration -run '^TestGuestContainers' -v ./test/integration/
package integration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/guest"
)

const guestPrefix = "vgo-agent-guest-"

// container is a Communicator that runs commands with "docker exec".
type container struct {
	core.Communicator // unused methods

	name string
}

func (c container) Execute(ctx context.Context, command core.GuestCommand) (int, error) {
	args := []string{"exec", "-i"}
	if command.Sudo {
		args = append(args, "-u", "0")
	}
	cmd := exec.CommandContext(ctx, "docker", append(args, c.name, "sh")...)
	cmd.Stdin = strings.NewReader(command.Line + "\nexit\n")
	cmd.Stdout, cmd.Stderr = command.Stdout, command.Stderr
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode(), nil
	}
	return 0, err
}

type guestImage struct {
	image, want string
	// systemd starts the image's own init, which needs a privileged container.
	systemd bool
	// prepare makes the container more like a machine.
	prepare string
	// hostname is the name the system must have after "web.example.test".
	hostname string
	// persists prints the name from where the system keeps it.
	persists string
	// keys is the file of the keys.
	keys string
	// rsync says that vgo can install it.
	rsync bool
	// network says that a static address is set up on the second interface.
	network bool
	// after must succeed at the end.
	after string
}

const (
	short = "web"
	whole = "web.example.test"
)

var guestImages = []guestImage{
	{image: "alpine:3", want: guest.Alpine, hostname: short, rsync: true},
	{image: "debian:12", want: guest.Debian, hostname: short, rsync: true},
	{image: "ubuntu:24.04", want: guest.Ubuntu, hostname: short, rsync: true},
	{image: "kalilinux/kali-rolling:latest", want: guest.Kali, hostname: short, rsync: true},
	{image: "elementary/docker:stable", want: guest.Elementary, hostname: short, rsync: true},
	{image: "fedora:latest", want: guest.Fedora, hostname: whole, rsync: true},
	{image: "rockylinux:9", want: guest.Rocky, hostname: whole, rsync: true},
	{image: "almalinux:9", want: guest.Alma, hostname: whole, rsync: true},
	{image: "quay.io/centos/centos:stream9", want: guest.CentOS, hostname: whole, rsync: true},
	{image: "registry.access.redhat.com/ubi9/ubi:latest", want: guest.RedHat, hostname: whole, rsync: true},
	{image: "amazonlinux:2023", want: guest.Amazon, hostname: whole, rsync: true},
	{image: "opensuse/leap:15", want: guest.SUSE, hostname: short, rsync: true, persists: "cut -d. -f1 /etc/HOSTNAME"},
	{image: "archlinux:latest", want: guest.Arch, hostname: short, rsync: true},
	{image: "alt:latest", want: guest.Alt, hostname: whole, rsync: true},
	{image: "photon:latest", want: guest.Photon, hostname: whole},
	{image: "aclemons/slackware:latest", want: guest.Slackware, hostname: whole, persists: "cat /etc/HOSTNAME",
		prepare: "slackpkg -batch=on -default_answer=y update && slackpkg -batch=on -default_answer=y install net-tools network-scripts libmnl elfutils kmod",
		network: true},
	{image: "gentoo/stage3:latest", want: guest.Gentoo, hostname: short,
		persists: ". /etc/conf.d/hostname; echo $hostname",
		prepare:  "mkdir -p /run/openrc && touch /run/openrc/softlevel", network: true,
		after: "test -L /etc/runlevels/default/net.eth1"},
	{image: "ghcr.io/void-linux/void-glibc:latest", want: guest.Linux, hostname: whole},
	{image: "openwrt/rootfs:latest", want: guest.OpenWrt, hostname: whole, rsync: true,
		prepare:  "mkdir -p /var/lock /var/run /tmp/run && /bin/config_generate",
		persists: "uci get system.@system[0].hostname", keys: "/etc/dropbear/authorized_keys"},
	{image: "tatsushid/tinycore:latest", want: guest.TinyCore, hostname: whole, network: true},

	{image: "archlinux:latest", want: guest.Arch, systemd: true, hostname: short, network: true,
		prepare: "systemctl start systemd-networkd"},
	{image: "gentoo/stage3:systemd", want: guest.Gentoo, systemd: true, hostname: short, network: true,
		prepare: "systemctl start systemd-networkd"},
	{image: "almalinux/9-init:latest", want: guest.Alma, systemd: true, hostname: whole, network: true,
		// There is no udev in a container. NetworkManager does without where /sys is read-only.
		prepare: "dnf -y -q install NetworkManager iproute && mount -o remount,bind,ro /sys && systemctl restart NetworkManager"},
}

func TestGuestContainers(t *testing.T) {
	if out, err := dockerCLI(t, "version"); err != nil {
		t.Skipf("no Docker: %v\n%s", err, out)
	}
	network := guestPrefix + "net"
	dockerOut(t, "network", "create", "--subnet", "10.213.77.0/24", network)
	t.Cleanup(func() { dockerOut(t, "network", "rm", network) })
	for i, g := range guestImages {
		name := g.want
		if g.systemd {
			name += "-systemd"
		}
		t.Run(name, func(t *testing.T) { testGuestImage(t, g, network, guestPrefix+name, 20+i) })
	}
}

func testGuestImage(t *testing.T, g guestImage, network, name string, host int) {
	if _, err := dockerCLI(t, "image", "inspect", g.image); err != nil {
		if out, err := dockerCLI(t, "pull", "-q", g.image); err != nil {
			t.Skipf("pull %s: %v\n%s", g.image, err, out)
		}
		t.Cleanup(func() { _, _ = dockerCLI(t, "rmi", g.image) })
	}
	args := []string{"run", "-d", "--name", name, "--hostname", "before", "--cpus", "2", "--memory", "2g"}
	if g.systemd {
		args = append(args, "--privileged", "--cgroupns=private", "--tmpfs", "/run", "--tmpfs", "/tmp", g.image, "/sbin/init")
	} else {
		// For the name and the interfaces of the container, which are its own.
		args = append(args, "--privileged", "--entrypoint", "", g.image, "sh", "-c", "while :; do sleep 60; done")
	}
	dockerOut(t, args...)
	t.Cleanup(func() { dockerOut(t, "rm", "-f", "-v", name) })
	dockerOut(t, "network", "connect", network, name)
	c := container{name: name}
	in := func(line string) string {
		t.Helper()
		var out, problem bytes.Buffer
		status, err := c.Execute(t.Context(), core.GuestCommand{Line: line, Stdout: &out, Stderr: &problem})
		if err != nil || status != 0 {
			t.Fatalf("%s: %v, status %d: %s%s", line, err, status, &out, &problem)
		}
		return strings.TrimSpace(out.String())
	}
	if g.systemd {
		time.Sleep(5 * time.Second)
	}
	if g.prepare != "" {
		in(g.prepare)
	}

	found, err := guest.Detect(t.Context(), c, "")
	if err != nil || found.Name() != g.want {
		t.Fatalf("detected %v %v, want %s", found, err, g.want)
	}

	for range 2 {
		if err := found.(core.HostnameSetter).SetHostname(t.Context(), c, whole); err != nil {
			t.Fatalf("hostname: %v", err)
		}
	}
	persists := g.persists
	if persists == "" {
		persists = "cat /etc/hostname"
	}
	if got := in(persists); got != g.hostname {
		t.Errorf("the name kept is %q, want %q", got, g.hostname)
	}
	if g.want != guest.OpenWrt { // its reload needs a running system
		if got := in("uname -n"); got != g.hostname {
			t.Errorf("named %q, want %q", got, g.hostname)
		}
		if got := in("grep -c 'web.example.test' /etc/hosts"); got != "1" {
			t.Errorf("%s lines of /etc/hosts have the name", got)
		}
	}

	const first = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMs4sEc7K9wVAMGgPJXEXI5vGHc2F4CXgzmCqPM4cLLv it's $(x)"
	keys := g.keys
	if keys == "" {
		keys = "~/.ssh/authorized_keys"
	}
	in("mkdir -p $(dirname " + keys + "); printf '# kept' > " + keys)
	for range 2 {
		if err := found.InsertPublicKey(t.Context(), c, first); err != nil {
			t.Fatalf("insert the key: %v", err)
		}
	}
	if got := in("cat " + keys); got != "# kept\n"+first {
		t.Errorf("keys %q", got)
	}
	if err := found.RemovePublicKey(t.Context(), c, first); err != nil {
		t.Fatalf("remove the key: %v", err)
	}
	if got := in("cat " + keys); got != "# kept" {
		t.Errorf("keys %q after the removal", got)
	}

	if !g.systemd {
		err := found.(core.RsyncPreparer).PrepareRsync(t.Context(), c, "/srv/a folder")
		switch {
		case g.rsync && err != nil:
			t.Errorf("rsync: %v", err)
		case g.rsync:
			in("rsync --version >/dev/null && test -d '/srv/a folder'")
		case err != nil && !errors.Is(err, guest.ErrRsyncMissing):
			t.Errorf("rsync: %v, want %v or none", err, guest.ErrRsyncMissing)
		}
	}

	if g.network {
		mac := strings.TrimSpace(in("cat /sys/class/net/eth1/address"))
		address := fmt.Sprintf("10.213.77.%d", host+100)
		for range 2 {
			err := found.(core.NetworkConfigurer).ConfigureNetworks(t.Context(), c, []core.GuestNetwork{{
				Interface: 1, MAC: strings.ReplaceAll(mac, ":", ""), IP: address, Netmask: "255.255.255.0", AutoConfig: true,
			}})
			if err != nil {
				t.Fatalf("networks: %v", err)
			}
		}
		addresses := ""
		for range 10 {
			if addresses = in("ip addr show eth1 2>/dev/null || ifconfig eth1"); strings.Contains(addresses, address) {
				break
			}
			time.Sleep(time.Second)
		}
		expect(t, addresses, address)
	}
	if g.after != "" {
		in(g.after)
	}
}

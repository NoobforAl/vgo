//go:build integration

package integration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// bridgeInterface is the host interface a public network is bridged to:
// VGO_TEST_BRIDGE, else the first one that is up and not a virtual switch.
func bridgeInterface(t *testing.T, vboxmanage string) string {
	t.Helper()
	if name := os.Getenv("VGO_TEST_BRIDGE"); name != "" {
		return name
	}
	out, err := exec.CommandContext(context.Background(), vboxmanage, "list", "bridgedifs").Output()
	if err != nil {
		t.Fatalf("list the bridged interfaces: %v", err)
	}
	var name string
	for line := range strings.Lines(strings.ReplaceAll(string(out), "\r", "")) {
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "Name":
			name = value
		case "Status":
			if value == "Up" && !strings.Contains(name, "Hyper-V") && !strings.Contains(name, "TAP") {
				return name
			}
		}
	}
	t.Skip("no host interface is up to bridge to; set VGO_TEST_BRIDGE")
	return ""
}

// guestAdditions is the image VirtualBox ships, used as a DVD.
func guestAdditions(t *testing.T, vboxmanage string) string {
	t.Helper()
	path := filepath.Join(filepath.Dir(vboxmanage), "VBoxGuestAdditions.iso")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("no image to use as a DVD: %v", err)
	}
	return path
}

// rubyString quotes a path for a Ruby string in single quotes.
func rubyString(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), "'", `\'`) + "'"
}

// A public network takes an address from the network of the host, a host-only
// network one from VirtualBox's DHCP server, a provisioner reboots the machine
// and the next one runs after it, and a DVD is attached.
func TestVirtualBoxPublicDHCPRebootDVD(t *testing.T) {
	r, vboxmanage := start(t)
	before := hostNetworks(t, vboxmanage)
	t.Cleanup(func() {
		if after := hostNetworks(t, vboxmanage); before != after {
			t.Errorf("the host networks changed:\nbefore\n%s\nafter\n%s", before, after)
		}
	})
	bridge := bridgeInterface(t, vboxmanage)
	dvd := guestAdditions(t, vboxmanage)

	r.vagrantfile(`  config.vm.network "public_network", bridge: ` + rubyString(bridge) + `
  # The address only names the subnet of the host-only network.
  config.vm.network "private_network", type: "dhcp", ip: "192.168.56.10"
  config.vm.disk :dvd, name: "additions", file: ` + rubyString(dvd) + `
  config.vm.provision "first", type: "shell", privileged: false,
    inline: "cat /proc/sys/kernel/random/boot_id > /home/vagrant/boot1"
  config.vm.provision "reboot", type: "shell", reboot: true
  config.vm.provision "second", type: "shell", privileged: false,
    inline: "cat /proc/sys/kernel/random/boot_id > /home/vagrant/boot2"`)
	guest := func(line string) string {
		t.Helper()
		return r.ok("ssh", "-c", line)
	}

	r.ok("validate")
	r.ok("up")

	// eth0 is NAT, eth1 the public network, eth2 the host-only one.
	public := guest("ip -4 -o addr show dev eth1")
	if !strings.Contains(public, "inet ") {
		t.Errorf("the public network has no address: %q", public)
	}
	if strings.Contains(public, "192.168.56.") || strings.Contains(public, "10.0.2.") {
		t.Errorf("the public network has an address of another network: %q", public)
	}
	expect(t, guest("ip -4 -o addr show dev eth2"), "inet 192.168.56.")

	boots := guest("cat /home/vagrant/boot1 /home/vagrant/boot2")
	if ids := strings.Fields(boots); len(ids) != 2 || ids[0] == ids[1] {
		t.Errorf("the machine did not reboot between the provisioners: %q", boots)
	}

	expect(t, guest("sudo blkid /dev/sr0"), `LABEL="VBox_GAs_`)

	r.ok("destroy", "--force")
	expect(t, r.ok("status"), "not created")
}

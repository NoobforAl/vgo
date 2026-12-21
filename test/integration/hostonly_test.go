//go:build integration

package integration

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// hostOnlyNames returns the names of the host-only interfaces.
func hostOnlyNames(t *testing.T, vboxmanage string) []string {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), vboxmanage, "list", "hostonlyifs").Output()
	if err != nil {
		t.Fatalf("list the host-only interfaces: %v", err)
	}
	var names []string
	for line := range strings.Lines(strings.ReplaceAll(string(out), "\r", "")) {
		if name, ok := strings.CutPrefix(line, "Name:"); ok {
			names = append(names, strings.TrimSpace(name))
		}
	}
	return names
}

// The address is in a subnet no host-only network of this computer has, so vgo
// creates one. Creating it needs administrator rights on Windows. vgo never
// removes a network, so the test does.
const newSubnetAddress = "192.168.231.10"

func TestVirtualBoxCreatesHostOnlyNetwork(t *testing.T) {
	r, vboxmanage := start(t)
	before := hostOnlyNames(t, vboxmanage)
	if strings.Contains(hostNetworks(t, vboxmanage), "192.168.231.") {
		t.Skip("this computer has a host-only network in 192.168.231.0/24 already")
	}
	t.Cleanup(func() {
		for _, name := range hostOnlyNames(t, vboxmanage) {
			if slices.Contains(before, name) {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			out, err := exec.CommandContext(ctx, vboxmanage, "hostonlyif", "remove", name).CombinedOutput()
			cancel()
			if err != nil {
				t.Errorf("remove the host-only interface %q: %v\n%s", name, err, out)
			} else {
				t.Logf("removed the host-only interface %q", name)
			}
		}
	})

	r.vagrantfile(`  config.vm.network "private_network", ip: "` + newSubnetAddress + `"`)
	out, err := r.vgo("up")
	if err != nil {
		t.Fatalf("up (creating a host-only network needs administrator rights on Windows): %v", err)
	}
	expect(t, out, "Adapter 2: hostonly")
	if len(hostOnlyNames(t, vboxmanage)) != len(before)+1 {
		t.Errorf("no new host-only interface: before %v", before)
	}
	expect(t, r.ok("ssh", "-c", "ip -4 addr show"), newSubnetAddress)

	r.ok("destroy", "--force")
}

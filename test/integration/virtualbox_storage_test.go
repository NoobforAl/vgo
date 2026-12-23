//go:build integration

package integration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
)

var capacityLine = regexp.MustCompile(`(?m)^Capacity:\s+(\d+) MBytes`)

// storageOf returns the settings of the machine of the project.
func (r *run) storageOf(vboxmanage string) driver.Info {
	r.t.Helper()
	id, err := os.ReadFile(filepath.Join(r.project, ".vgo", "machines", "default", "virtualbox", "id"))
	if err != nil {
		r.t.Fatal(err)
	}
	out, err := exec.CommandContext(context.Background(), vboxmanage,
		"showvminfo", strings.TrimSpace(string(id)), "--machinereadable").Output()
	if err != nil {
		r.t.Fatalf("showvminfo: %v", err)
	}
	return driver.ParseInfo(string(out))
}

// attached returns where the media of the machine are.
func attached(info driver.Info) (primary string, all []string) {
	for _, c := range info.Controllers {
		for _, m := range c.Media {
			if m.UUID == "" {
				continue
			}
			all = append(all, m.Location)
			if m.Port == 0 && m.Device == 0 && primary == "" && !strings.HasSuffix(m.Location, ".iso") {
				primary = m.Location
			}
		}
	}
	return primary, all
}

func capacityOf(t *testing.T, vboxmanage, disk string) int {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), vboxmanage, "showmediuminfo", "disk", disk).Output()
	if err != nil {
		t.Fatalf("showmediuminfo: %v", err)
	}
	m := capacityLine.FindSubmatch(out)
	if m == nil {
		t.Fatalf("no capacity in:\n%s", out)
	}
	n, err := strconv.Atoi(string(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

const userData = `  config.vm.cloud_init content_type: "text/cloud-config", inline: "hostname: from-cloud-init"`

func dataDisk(size string) string {
	return `  config.vm.disk :disk, name: "data", size: "` + size + `"`
}

// A data disk is made, filled, grown with the primary one and removed again,
// and the cloud-init seed is read inside the guest.
func TestVirtualBoxDisksAndCloudInit(t *testing.T) {
	r, vboxmanage := start(t)
	guest := func(line string) string {
		t.Helper()
		return r.ok("ssh", "-c", line)
	}

	// Linux looks for disks in parallel, so on a busy computer the second one can
	// become sda. Their place on the bus is what vgo chooses: this puts the
	// directory of the first or the second disk in $d.
	const (
		first  = "d=$(for s in /sys/block/sd*; do readlink -f $s; done | sort | sed -n 1p); "
		second = "d=$(for s in /sys/block/sd*; do readlink -f $s; done | sort | sed -n 2p); "
	)

	r.vagrantfile(dataDisk("1GB") + "\n" + userData)
	// The test box may have no cloud-init; vgo then says so and keeps the
	// machine, which answered.
	if out, err := r.vgo("up"); err != nil && !strings.Contains(out, "cloud-init is not found") {
		t.Fatalf("up: %v", err)
	}
	expect(t, guest(second+"echo sectors=$(cat $d/size)"), "sectors=2097152")
	seed := guest("sudo modprobe isofs; sudo mkdir -p /tmp/seed && " +
		"sudo mount -t iso9660 -o ro /dev/sr0 /tmp/seed && " +
		"cat /tmp/seed/meta-data /tmp/seed/user-data; sudo blkid /dev/sr0; sudo umount /tmp/seed")
	for _, part := range []string{"instance-id: i-", "hostname: from-cloud-init", "multipart/mixed", `LABEL="cidata"`} {
		expect(t, seed, part)
	}
	guest(second + "echo marker | sudo dd of=/dev/${d##*/} conv=fsync 2>/dev/null")

	primary, _ := attached(r.storageOf(vboxmanage))
	larger := capacityOf(t, vboxmanage, primary) + 1024
	r.ok("halt")
	r.vagrantfile(dataDisk("2GB") + "\n" +
		`  config.vm.disk :disk, primary: true, size: "` + strconv.Itoa(larger) + `MB"`)
	// The disks grow as they are used, far below what they can hold.
	r.ok("up", "--ignore-disk-space")
	expect(t, guest(second+"echo sectors=$(cat $d/size)"), "sectors=4194304")
	expect(t, guest(first+"echo sectors=$(cat $d/size)"), "sectors="+strconv.Itoa(larger*2048))
	expect(t, guest(second+"sudo head -c 6 /dev/${d##*/}"), "marker")
	_, media := attached(r.storageOf(vboxmanage))
	if len(media) != 2 {
		t.Errorf("media after the seed was taken away = %q", media)
	}

	r.ok("halt")
	// vgo compares with this size on the next "up". While the machine runs,
	// VBoxManage can still show the size from before the change.
	primary, _ = attached(r.storageOf(vboxmanage))
	if got := capacityOf(t, vboxmanage, primary); got != larger {
		t.Errorf("VirtualBox says the primary disk has %d MB, want %d", got, larger)
	}
	r.vagrantfile("")
	r.ok("up")
	expect(t, guest("test -e /sys/block/sdb || echo gone"), "gone")
	_, media = attached(r.storageOf(vboxmanage))
	if len(media) != 1 {
		t.Fatalf("media = %q", media)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(r.storageOf(vboxmanage).CfgFile), "data.vdi")); !os.IsNotExist(err) {
		t.Errorf("the removed disk is still there: %v", err)
	}
}

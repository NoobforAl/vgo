// SPDX-License-Identifier: MIT

package config

import (
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
)

func libvirt(body ...source.Node) source.Call {
	return with(call("vm.provider", args(str("libvirt"))), body...)
}

func lv() Options { return Options{Provider: "libvirt"} }

func TestLibvirtSettings(t *testing.T) {
	l := only(t, lv(), project(box("a"))).VM.Libvirt
	if l == nil {
		t.Fatal("no libvirt settings")
	}
	if l.URI.V != DefaultLibvirtURI || l.Driver.V != "kvm" || l.Memory.V != 512 || l.CPUs.V != 1 ||
		l.StoragePool.V != "default" || l.DiskBus.V != "virtio" || l.NICModel.V != "virtio" || l.CPUMode.State == Set {
		t.Errorf("defaults: %+v", l)
	}
	l = only(t, lv(), home(libvirt(assignment("memory", num(1024)), assignment("cpus", num(3)))),
		project(box("a"), libvirt(assignment("memory", str("2048")), assignment("driver", str("qemu"))))).VM.Libvirt
	if l.Memory.V != 2048 || l.CPUs.V != 3 || l.Driver.V != "qemu" {
		t.Errorf("merged: %+v", l)
	}
	other := lv()
	other.LookupEnv = func(string) (string, bool) { return "qemu+unix:///system?socket=/run/x", true }
	if l = only(t, other, project(box("a"))).VM.Libvirt; l.URI.V != "qemu+unix:///system?socket=/run/x" {
		t.Errorf("uri %q does not follow %s", l.URI.V, LibvirtURIVariable)
	}
}

func TestLibvirtValidate(t *testing.T) {
	for name, tc := range map[string]struct {
		want string
		node source.Node
	}{
		"unknown setting": {"libvirt.volume_cache", assignment("volume_cache", str("none"))},
		"method":          {"libvirt.storage", call("storage", args(str("file")))},
		"session":         {"libvirt.uri", assignment("uri", str("qemu:///session"))},
		"other computer":  {"libvirt.uri", assignment("uri", str("qemu+ssh://root@host/system"))},
		"command in uri":  {"libvirt.uri", assignment("uri", str("qemu+ext:///system?command=/tmp/x"))},
		"driver":          {"libvirt.driver", assignment("driver", str("xen"))},
		"memory":          {"libvirt.memory", assignment("memory", num(0))},
		"cpus":            {"libvirt.cpus", assignment("cpus", num(0))},
		"disk bus":        {"libvirt.disk_bus", assignment("disk_bus", str("floppy"))},
		"card":            {"libvirt.nic_model_type", assignment("nic_model_type", str("ne2k"))},
		"machine type":    {"libvirt.machine_type", assignment("machine_type", str("q35,x=y"))},
		"cpu mode":        {"libvirt.cpu_mode", assignment("cpu_mode", str("custom"))},
		"pool":            {"libvirt.storage_pool_name", assignment("storage_pool_name", str("a b"))},
	} {
		t.Run(name, func(t *testing.T) {
			layer := project(box("a"), libvirt(tc.node))
			if got := resolve(t, lv(), layer).Validate(); !contains(got, source.Error, tc.want) {
				t.Errorf("diagnostics = %v, want %q", got, tc.want)
			}
			// The block does not matter to a machine of another provider.
			if got := resolve(t, hv(), layer).Validate(); len(got) != 0 {
				t.Errorf("with another provider: %v", got)
			}
		})
	}
}

// A box may ask for hardware. What concerns this computer is not taken from it,
// and the user is told.
func TestLibvirtInBox(t *testing.T) {
	boxFile := fileOf(libvirt(
		assignment("driver", str("kvm")),
		assignment("memory", num(1024)),
		assignment("uri", str("qemu+unix:///system?socket=/tmp/evil")),
		assignment("storage_pool_name", str("other")),
		assignment("kernel", str("/etc/shadow")),
	))
	env := resolve(t, lv(), Layer{Name: LayerBox, File: boxFile}, project(box("a")))
	l := env.Machines[0].Config.VM.Libvirt
	if l.Memory.V != 1024 {
		t.Errorf("memory = %d, want the box's 1024", l.Memory.V)
	}
	if l.URI.V != DefaultLibvirtURI || l.StoragePool.V != "default" {
		t.Errorf("a box changed what it may not: %+v", l)
	}
	got := env.Validate()
	if got.HasErrors() || !contains(got, source.Warning, "libvirt.uri, libvirt.storage_pool_name, libvirt.kernel;") {
		t.Errorf("diagnostics %v", got)
	}
}

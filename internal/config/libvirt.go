package config

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// Libvirt holds the settings of the libvirt provider. Their names are those of
// the community plugin vagrant-libvirt.
type Libvirt struct {
	URI         Value[string]
	Driver      Value[string] // "kvm" or "qemu"
	Memory      Value[int]    // MB
	CPUs        Value[int]
	MachineType Value[string] // empty: what libvirt chooses
	CPUMode     Value[string] // empty: what the provider chooses for the driver
	StoragePool Value[string]
	DiskBus     Value[string]
	NICModel    Value[string]

	// unread is what vgo does not carry out. It counts only when the provider
	// is used: such a block was ignored before vgo had one, and it is often
	// beside those of other providers.
	unread []unreadSetting
}

// unreadSetting is a part of a libvirt block that has no effect.
type unreadSetting struct {
	what    string
	fromBox bool
	pos     source.Pos
}

var libvirtFields = fields[Libvirt]{
	key("uri", func(l *Libvirt) *Value[string] { return &l.URI }, readString),
	key("driver", func(l *Libvirt) *Value[string] { return &l.Driver }, readName),
	key("memory", func(l *Libvirt) *Value[int] { return &l.Memory }, readInt),
	key("cpus", func(l *Libvirt) *Value[int] { return &l.CPUs }, readInt),
	key("machine_type", func(l *Libvirt) *Value[string] { return &l.MachineType }, readName),
	key("cpu_mode", func(l *Libvirt) *Value[string] { return &l.CPUMode }, readName),
	key("storage_pool_name", func(l *Libvirt) *Value[string] { return &l.StoragePool }, readString),
	key("disk_bus", func(l *Libvirt) *Value[string] { return &l.DiskBus }, readName),
	key("nic_model_type", func(l *Libvirt) *Value[string] { return &l.NICModel }, readName),
}

const (
	// DefaultLibvirtURI is the libvirt of the system, on this computer.
	DefaultLibvirtURI = "qemu:///system"
	// LibvirtURIVariable is the environment variable that names another default
	// for every program of libvirt.
	LibvirtURIVariable = "LIBVIRT_DEFAULT_URI"

	defaultLibvirtDriver = "kvm"
)

// boxMaySet are the settings a box may use: the hardware its system was built
// for. The connection, the driver and the storage belong to this computer.
var boxMaySet = []string{"memory", "cpus", "machine_type", "cpu_mode", "disk_bus", "nic_model_type"}

// libvirt decodes one libvirt provider block.
func (d *decoder) libvirt(b *source.Block) *Libvirt {
	l := &Libvirt{}
	skip := func(pos source.Pos, what string) {
		l.unread = append(l.unread, unreadSetting{what: what, fromBox: d.fromBox, pos: pos})
	}
	for _, u := range b.Unread {
		skip(u.Pos, u.Message)
	}
	for _, n := range b.Body {
		switch n := n.(type) {
		case source.Setting:
			name := strings.Join(n.Path, ".")
			_, known := libvirtFields.find(name)
			switch {
			// Most boxes name the driver that is the default anyway.
			case d.fromBox && name == "driver" && n.Value.Str == defaultLibvirtDriver:
			case !known, d.fromBox && !slices.Contains(boxMaySet, name):
				skip(n.Pos, "libvirt."+name)
			default:
				assign(d, libvirtFields, l, "libvirt", name, n.Value, n.Pos)
			}
		case source.Call:
			skip(n.Pos, "libvirt."+strings.Join(n.Path, "."))
		default:
			d.errorf(source.Pos{}, "unsupported configuration node %T", n)
		}
	}
	return l
}

// compileLibvirt merges the blocks of all layers and applies the defaults.
func compileLibvirt(env *Environment, blocks []*Libvirt) *Libvirt {
	out := &Libvirt{}
	for _, b := range blocks {
		libvirtFields.merge(out, b)
		out.unread = append(out.unread, b.unread...)
	}
	uri, _ := env.lookupEnv(LibvirtURIVariable)
	fallback(&out.URI, cmp.Or(uri, DefaultLibvirtURI))
	fallback(&out.Driver, defaultLibvirtDriver)
	fallback(&out.Memory, 512)
	fallback(&out.CPUs, 1)
	fallback(&out.StoragePool, "default")
	fallback(&out.DiskBus, "virtio")
	fallback(&out.NICModel, "virtio")
	return out
}

var (
	libvirtDrivers   = []string{"kvm", "qemu"}
	libvirtCPUModes  = []string{"host-model", "host-passthrough", "maximum"}
	libvirtDiskBuses = []string{"virtio", "sata", "scsi", "ide"}
	libvirtNICModels = []string{"virtio", "e1000", "e1000e", "rtl8139"}

	// The connection must be to the libvirt of this computer: vgo reaches a
	// machine by an address only this computer has.
	libvirtURI = regexp.MustCompile(`^qemu(:///system|\+unix:///system(\?socket=/[A-Za-z0-9_./-]+)?)$`)
	// libvirtName is the name of a storage pool or a machine type.
	libvirtName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,99}$`)
)

// ValidLibvirtURI reports whether vgo can work with the libvirt at uri.
func ValidLibvirtURI(uri string) bool { return libvirtURI.MatchString(uri) }

// libvirt checks the settings of a libvirt machine.
func (c *checker) libvirt(vm *VM) {
	l := vm.Libvirt
	if l == nil {
		return
	}
	var ofBox []string
	for _, u := range l.unread {
		if !u.fromBox {
			c.errorf(u.pos, "the libvirt provider of vgo does not support this: %s; its settings are: %s", u.what, libvirtFields.names())
		} else if !slices.Contains(ofBox, u.what) {
			ofBox = append(ofBox, u.what)
		}
	}
	if len(ofBox) > 0 {
		c.warnf(source.Pos{}, "vgo does not take these libvirt settings from the box: %s; "+
			"where one of them is needed, set it in your own Vagrantfile", strings.Join(ofBox, ", "))
	}
	if !ValidLibvirtURI(l.URI.V) {
		c.errorf(l.URI.Pos, "libvirt.uri must be \"qemu:///system\" or \"qemu+unix:///system?socket=/path\": "+
			"vgo supports neither the session of a user nor another computer")
	}
	for _, n := range []struct {
		name  string
		value Value[int]
		least int
	}{{"memory", l.Memory, 32}, {"cpus", l.CPUs, 1}} {
		if n.value.V < n.least {
			c.errorf(n.value.Pos, "libvirt.%s must be at least %d", n.name, n.least)
		}
	}
	for _, s := range []struct {
		name     string
		value    Value[string]
		accepted []string
		optional bool
	}{
		{"driver", l.Driver, libvirtDrivers, false},
		{"cpu_mode", l.CPUMode, libvirtCPUModes, true},
		{"disk_bus", l.DiskBus, libvirtDiskBuses, false},
		{"nic_model_type", l.NICModel, libvirtNICModels, false},
	} {
		if s.optional && s.value.State != Set {
			continue
		}
		if !slices.Contains(s.accepted, s.value.V) {
			c.errorf(s.value.Pos, "libvirt.%s %q is not supported; accepted: %s", s.name, s.value.V, strings.Join(s.accepted, ", "))
		}
	}
	if l.Driver.V == "qemu" && strings.HasPrefix(l.CPUMode.V, "host-") {
		c.errorf(l.CPUMode.Pos, "libvirt.cpu_mode %q needs the driver \"kvm\"", l.CPUMode.V)
	}
	if t, ok := l.MachineType.Get(); ok && !libvirtName.MatchString(t) {
		c.errorf(l.MachineType.Pos, "libvirt.machine_type %q is not the name of a machine type such as \"q35\"", t)
	}
	if !libvirtName.MatchString(l.StoragePool.V) {
		c.errorf(l.StoragePool.Pos, "libvirt.storage_pool_name %q is not a name vgo accepts: "+
			"letters, digits, \"_\", \".\" and \"-\"", l.StoragePool.V)
	}
}

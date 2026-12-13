// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"encoding/hex"
	"slices"
	"strings"
	"unicode"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// HyperV holds the settings of the hyperv provider.
type HyperV struct {
	IPAddressTimeout Value[int] // seconds
	Memory           Value[int] // MB
	MaxMemory        Value[int] // MB; set, it turns dynamic memory on
	CPUs             Value[int]
	VMName           Value[string]
	VLANID           Value[int]
	MAC              Value[string]
	LinkedClone      Value[bool]
	// DifferencingDisk is the old name of LinkedClone.
	DifferencingDisk               Value[bool]
	AutoStartAction                Value[string]
	AutoStopAction                 Value[string]
	EnableCheckpoints              Value[bool]
	EnableAutomaticCheckpoints     Value[bool]
	EnableVirtualizationExtensions Value[bool]
	EnableEnhancedSessionMode      Value[bool]

	// IntegrationServices is vm_integration_services, sorted by name.
	IntegrationServices []IntegrationService
}

// IntegrationService turns one Hyper-V integration service on or off.
type IntegrationService struct {
	Name   string
	Enable bool
	Pos    source.Pos
}

var hyperVFields = fields[HyperV]{
	key("ip_address_timeout", func(h *HyperV) *Value[int] { return &h.IPAddressTimeout }, readInt),
	key("memory", func(h *HyperV) *Value[int] { return &h.Memory }, readInt),
	key("maxmemory", func(h *HyperV) *Value[int] { return &h.MaxMemory }, readInt),
	key("cpus", func(h *HyperV) *Value[int] { return &h.CPUs }, readInt),
	key("vmname", func(h *HyperV) *Value[string] { return &h.VMName }, readString),
	key("vlan_id", func(h *HyperV) *Value[int] { return &h.VLANID }, readInt),
	key("mac", func(h *HyperV) *Value[string] { return &h.MAC }, readString),
	key("linked_clone", func(h *HyperV) *Value[bool] { return &h.LinkedClone }, readBool),
	key("differencing_disk", func(h *HyperV) *Value[bool] { return &h.DifferencingDisk }, readBool),
	key("auto_start_action", func(h *HyperV) *Value[string] { return &h.AutoStartAction }, readName),
	key("auto_stop_action", func(h *HyperV) *Value[string] { return &h.AutoStopAction }, readName),
	key("enable_checkpoints", func(h *HyperV) *Value[bool] { return &h.EnableCheckpoints }, readBool),
	key("enable_automatic_checkpoints", func(h *HyperV) *Value[bool] { return &h.EnableAutomaticCheckpoints }, readBool),
	key("enable_virtualization_extensions", func(h *HyperV) *Value[bool] { return &h.EnableVirtualizationExtensions }, readBool),
	key("enable_enhanced_session_mode", func(h *HyperV) *Value[bool] { return &h.EnableEnhancedSessionMode }, readBool),
}

const integrationKey = "vm_integration_services"

// boxMayNotSet are settings a box Vagrantfile may not use, because they reach
// further than the machine itself: starting with this computer, and the
// channels between the machine and this computer.
var boxMayNotSet = []string{"auto_start_action", "enable_enhanced_session_mode", integrationKey}

// hyperV decodes one hyperv provider block.
func (d *decoder) hyperV(nodes []source.Node) *HyperV {
	h := &HyperV{}
	for _, n := range nodes {
		switch n := n.(type) {
		case source.Setting:
			name := strings.Join(n.Path, ".")
			switch {
			case d.fromBox && slices.Contains(boxMayNotSet, name):
				d.warnf(n.Pos, "hyperv.%s in a box Vagrantfile is ignored, because it acts on this computer; "+
					"set it in your own Vagrantfile", name)
			case name == integrationKey:
				d.integrationServices(h, n)
			default:
				assign(d, hyperVFields, h, "hyperv", name, n.Value, n.Pos)
			}
		case source.Call:
			d.errorf(n.Pos, "unknown hyperv method %q: the hyperv provider has only settings", strings.Join(n.Path, "."))
		default:
			d.errorf(source.Pos{}, "unsupported configuration node %T", n)
		}
	}
	return h
}

func (d *decoder) integrationServices(h *HyperV, s source.Setting) {
	entries, err := readMap(s.Value)
	if err != nil {
		d.errorf(s.Pos, "hyperv.%s: %v", integrationKey, err)
		return
	}
	for _, e := range entries {
		enable, err := readBool(e.Value)
		if err != nil {
			d.errorf(s.Pos, "hyperv.%s: %q: %v", integrationKey, e.Key, err)
			continue
		}
		h.putService(IntegrationService{Name: e.Key, Enable: enable, Pos: s.Pos})
	}
}

func (h *HyperV) putService(s IntegrationService) {
	i, found := slices.BinarySearchFunc(h.IntegrationServices, s.Name, func(x IntegrationService, name string) int {
		return strings.Compare(x.Name, name)
	})
	if found {
		h.IntegrationServices[i] = s
		return
	}
	h.IntegrationServices = slices.Insert(h.IntegrationServices, i, s)
}

// compileHyperV merges the blocks of all layers and applies the defaults.
func compileHyperV(blocks []*HyperV) *HyperV {
	out := &HyperV{}
	for _, b := range blocks {
		hyperVFields.merge(out, b)
		for _, s := range b.IntegrationServices {
			out.putService(s)
		}
	}
	fallback(&out.IPAddressTimeout, 120)
	fallback(&out.AutoStartAction, "Nothing")
	fallback(&out.AutoStopAction, "ShutDown")
	boolDefault(&out.LinkedClone, false)
	boolDefault(&out.DifferencingDisk, false)
	if out.DifferencingDisk.V {
		out.LinkedClone = set(true, out.DifferencingDisk.Pos)
	}
	boolDefault(&out.EnableCheckpoints, true)
	boolDefault(&out.EnableAutomaticCheckpoints, false)
	// Automatic checkpoints need checkpoints.
	if out.EnableAutomaticCheckpoints.V {
		out.EnableCheckpoints = set(true, out.EnableAutomaticCheckpoints.Pos)
	}
	boolDefault(&out.EnableVirtualizationExtensions, false)
	boolDefault(&out.EnableEnhancedSessionMode, false)
	return out
}

var (
	autoStartActions = []string{"Nothing", "StartIfRunning", "Start"}
	autoStopActions  = []string{"ShutDown", "TurnOff", "Save"}
)

// NormalMAC returns a MAC address as twelve upper case hex digits, the form
// Hyper-V takes. The second result is false for anything else.
func NormalMAC(mac string) (string, bool) {
	plain := strings.NewReplacer(":", "", "-", "").Replace(mac)
	if raw, err := hex.DecodeString(plain); err != nil || len(raw) != 6 {
		return "", false
	}
	return strings.ToUpper(plain), true
}

// hyperV checks the settings of a hyperv machine.
func (c *checker) hyperV(vm *VM) {
	h := vm.HyperV
	if h == nil {
		return
	}
	for _, n := range []struct {
		name  string
		value Value[int]
	}{
		{"ip_address_timeout", h.IPAddressTimeout}, {"memory", h.Memory},
		{"maxmemory", h.MaxMemory}, {"cpus", h.CPUs},
	} {
		if v, ok := n.value.Get(); ok && v < 1 {
			c.errorf(n.value.Pos, "hyperv.%s needs a positive integer", n.name)
		}
	}
	if memory, ok := h.Memory.Get(); ok {
		if most, ok := h.MaxMemory.Get(); ok && most < memory {
			c.errorf(h.MaxMemory.Pos, "hyperv.maxmemory (%d) must not be less than hyperv.memory (%d)", most, memory)
		}
	}
	if id, ok := h.VLANID.Get(); ok && (id < 1 || id > 4094) {
		c.errorf(h.VLANID.Pos, "hyperv.vlan_id must be between 1 and 4094")
	}
	if mac, ok := h.MAC.Get(); ok {
		if _, valid := NormalMAC(mac); !valid {
			c.errorf(h.MAC.Pos, `hyperv.mac must be six bytes in hex, such as "00155D012345"`)
		}
	}
	if name, ok := h.VMName.Get(); ok && (strings.TrimSpace(name) == "" || strings.ContainsFunc(name, unicode.IsControl)) {
		c.errorf(h.VMName.Pos, "hyperv.vmname must not be empty or hold control characters")
	}
	if a := h.AutoStartAction.V; !slices.Contains(autoStartActions, a) {
		c.errorf(h.AutoStartAction.Pos, "hyperv.auto_start_action %q is unknown; accepted: %s", a, strings.Join(autoStartActions, ", "))
	}
	if a := h.AutoStopAction.V; !slices.Contains(autoStopActions, a) {
		c.errorf(h.AutoStopAction.Pos, "hyperv.auto_stop_action %q is unknown; accepted: %s", a, strings.Join(autoStopActions, ", "))
	}
	if h.DifferencingDisk.Pos != (source.Pos{}) {
		c.warnf(h.DifferencingDisk.Pos, "hyperv.differencing_disk is deprecated; use hyperv.linked_clone")
	}
}

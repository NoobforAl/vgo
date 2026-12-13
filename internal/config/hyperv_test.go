// SPDX-License-Identifier: MIT

package config

import (
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
)

func hyperv(body ...source.Node) source.Call {
	return with(call("vm.provider", args(str("hyperv"))), body...)
}

func hv() Options { return Options{Provider: "hyperv"} }

func TestHyperVDefaults(t *testing.T) {
	h := only(t, hv(), project(box("a"))).VM.HyperV
	if h == nil {
		t.Fatal("no hyperv settings")
	}
	if h.IPAddressTimeout.V != 120 || h.AutoStartAction.V != "Nothing" || h.AutoStopAction.V != "ShutDown" {
		t.Errorf("timeout %d, start %q, stop %q", h.IPAddressTimeout.V, h.AutoStartAction.V, h.AutoStopAction.V)
	}
	if h.LinkedClone.V || !h.EnableCheckpoints.V || h.EnableAutomaticCheckpoints.V ||
		h.EnableVirtualizationExtensions.V || h.EnableEnhancedSessionMode.V {
		t.Errorf("flags: %+v", h)
	}
	for _, v := range []State{h.Memory.State, h.MaxMemory.State, h.CPUs.State, h.VMName.State, h.VLANID.State, h.MAC.State} {
		if v != Unset {
			t.Errorf("a setting nobody wrote is not unset: %+v", h)
		}
	}
}

func TestHyperVSettings(t *testing.T) {
	cfg := only(t, hv(),
		home(hyperv(
			assignment("memory", num(512)), assignment("cpus", num(1)),
			assignment("vm_integration_services", hash(kw("shutdown", flag(true)), kw("vss", flag(true)))),
		)),
		project(box("a"), hyperv(
			assignment("memory", str("2048")), assignment("maxmemory", num(4096)),
			assignment("vmname", str(`a'; Remove-VM * #`)), assignment("vlan_id", num(7)),
			assignment("mac", str("00:15:5d:01:23:45")), assignment("differencing_disk", flag(true)),
			assignment("auto_stop_action", str("Save")), assignment("enable_checkpoints", flag(false)),
			assignment("enable_automatic_checkpoints", flag(true)), assignment("ip_address_timeout", num(30)),
			assignment("enable_virtualization_extensions", flag(true)),
			assignment("vm_integration_services", hash(kw("vss", flag(false)), kw("heartbeat", flag(true)))),
		)))
	h := cfg.VM.HyperV
	if h.Memory.V != 2048 || h.MaxMemory.V != 4096 || h.CPUs.V != 1 || h.VLANID.V != 7 || h.IPAddressTimeout.V != 30 {
		t.Errorf("numbers: %+v", h)
	}
	if h.VMName.V != `a'; Remove-VM * #` {
		t.Errorf("vmname = %q", h.VMName.V)
	}
	if !h.LinkedClone.V || !h.EnableCheckpoints.V || !h.EnableAutomaticCheckpoints.V || h.AutoStopAction.V != "Save" {
		t.Errorf("flags: %+v", h)
	}
	var services []string
	for _, s := range h.IntegrationServices {
		state := "off"
		if s.Enable {
			state = "on"
		}
		services = append(services, s.Name+"="+state)
	}
	if want := []string{"heartbeat=on", "shutdown=on", "vss=off"}; !slices.Equal(services, want) {
		t.Errorf("services = %v, want %v", services, want)
	}
}

func TestHyperVRefused(t *testing.T) {
	for name, node := range map[string]struct {
		node source.Node
		want string
	}{
		"unknown key":    {assignment("gui", flag(true)), "unknown key"},
		"method":         {call("customize", args(list(str("x")))), "only settings"},
		"wrong kind":     {assignment("linked_clone", str("yes")), "true or false"},
		"services kind":  {assignment("vm_integration_services", list(str("vss"))), "a hash"},
		"services value": {assignment("vm_integration_services", hash(kw("vss", str("on")))), "true or false"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Resolve([]Layer{project(box("a"), hyperv(node.node))}, hv())
			if err == nil || !strings.Contains(err.Error(), node.want) {
				t.Errorf("error = %v, want one with %q", err, node.want)
			}
		})
	}
}

func TestHyperVValidate(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		severity   source.Severity
		body       []source.Node
	}{
		{"memory", "positive", source.Error, []source.Node{assignment("memory", num(0))}},
		{"maxmemory", "must not be less", source.Error, []source.Node{assignment("memory", num(1024)), assignment("maxmemory", num(512))}},
		{"vlan", "between 1 and 4094", source.Error, []source.Node{assignment("vlan_id", num(4095))}},
		{"mac", "six bytes", source.Error, []source.Node{assignment("mac", str("00155D01234*"))}},
		{"vmname", "must not be empty", source.Error, []source.Node{assignment("vmname", str(" "))}},
		{"start", "auto_start_action", source.Error, []source.Node{assignment("auto_start_action", str("always"))}},
		{"stop", "auto_stop_action", source.Error, []source.Node{assignment("auto_stop_action", str("save"))}},
		{"deprecated", "deprecated", source.Warning, []source.Node{assignment("differencing_disk", flag(false))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := resolve(t, hv(), project(box("a"), hyperv(tc.body...))).Validate()
			if !contains(got, tc.severity, tc.want) {
				t.Errorf("diagnostics = %v, want %q", got, tc.want)
			}
		})
	}
	if got := resolve(t, hv(), project(box("a"), hyperv(assignment("memory", num(512))))).Validate(); len(got) != 0 {
		t.Errorf("a good block: %v", got)
	}
}

// A box is made by someone else: what reaches further than its machine is left
// out, and the rest of its block still counts.
func TestHyperVInBox(t *testing.T) {
	boxFile := fileOf(hyperv(
		assignment("auto_start_action", str("Start")),
		assignment("enable_enhanced_session_mode", flag(true)),
		assignment("vm_integration_services", hash(kw("guest_service_interface", flag(true)))),
		assignment("memory", num(1024)),
	))
	env := resolve(t, hv(), Layer{Name: LayerBox, File: boxFile}, project(box("a")))
	h := env.Machines[0].Config.VM.HyperV
	if h.AutoStartAction.V != "Nothing" || h.EnableEnhancedSessionMode.V || len(h.IntegrationServices) != 0 {
		t.Errorf("a box changed what it may not: %+v", h)
	}
	if h.Memory.V != 1024 {
		t.Errorf("memory = %d, want the box's 1024", h.Memory.V)
	}
}

func TestNormalMAC(t *testing.T) {
	for in, want := range map[string]string{
		"00155d012345": "00155D012345", "00:15:5D:01:23:45": "00155D012345", "00-15-5d-01-23-45": "00155D012345",
		"": "", "00155D0123": "", "00155D01234G": "", "00155D0123456": "",
	} {
		got, ok := NormalMAC(in)
		if got != want || ok != (want != "") {
			t.Errorf("NormalMAC(%q) = %q, %v", in, got, ok)
		}
	}
}

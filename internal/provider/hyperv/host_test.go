// SPDX-License-Identifier: MIT

package hyperv

import (
	"errors"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/platform"
)

func TestUsable(t *testing.T) {
	answer := func(module bool, service string, admin, group bool) map[string]any {
		return map[string]any{
			"module": module, "service": service, "administrator": admin, "hypervAdministrator": group,
		}
	}
	for name, tt := range map[string]struct {
		os   string
		host *fakeHost
		want error
		text string
	}{
		"linux":    {"linux", &fakeHost{}, ErrWindowsOnly, "only runs on Windows"},
		"no shell": {"windows", &fakeHost{noShell: true}, ErrNoPowerShell, "powershell.exe"},
		"not enabled": {
			"windows", &fakeHost{check: answer(false, "", true, false)}, ErrNotEnabled, "Enable-WindowsOptionalFeature",
		},
		"no service": {"windows", &fakeHost{check: answer(true, "", true, false)}, ErrNotEnabled, "not enabled"},
		"stopped": {
			"windows", &fakeHost{check: answer(true, "Stopped", true, false)}, ErrServiceStopped, "it is Stopped",
		},
		"no rights": {
			"windows", &fakeHost{check: answer(true, "Running", false, false)}, ErrNotAllowed, "S-1-5-32-578",
		},
		"administrator": {"windows", &fakeHost{check: answer(true, "Running", true, false)}, nil, ""},
		"group member":  {"windows", &fakeHost{check: answer(true, "Running", false, true)}, nil, ""},
		"failing": {
			"windows", &fakeHost{fail: map[string]string{scriptCheck: "broken"}}, ErrPowerShell, "broken",
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := Descriptor(Options{Platform: platform.Platform{OS: tt.os}, Runner: tt.host})
			err := d.Usable(t.Context())
			if !errors.Is(err, tt.want) {
				t.Fatalf("Usable: %v, want %v", err, tt.want)
			}
			if err != nil && !strings.Contains(err.Error(), tt.text) {
				t.Errorf("the message lacks %q:\n%s", tt.text, err)
			}
		})
	}
}

func TestDescriptor(t *testing.T) {
	d := Descriptor(Options{})
	if d.Name != "hyperv" || d.Priority != 4 || !d.Defaultable || d.BoxOptional ||
		len(d.BoxFormats) != 1 || d.BoxFormats[0] != "hyperv" {
		t.Errorf("%+v", d)
	}
}

func TestSelectSwitch(t *testing.T) {
	twin := vmSwitch{ID: "99999999-2222-3333-4444-555555555555", Name: "Outside", Type: "Internal"}
	all := []vmSwitch{otherSwitch, defaultSwitch}
	for name, tt := range map[string]struct {
		all    []vmSwitch
		wanted []string
		want   string
		err    error
	}{
		"none":            {nil, nil, "", ErrNoSwitches},
		"only":            {[]vmSwitch{otherSwitch}, nil, otherSwitch.ID, nil},
		"default":         {all, nil, defaultSwitchID, nil},
		"by name":         {all, []string{"OUTSIDE"}, otherSwitch.ID, nil},
		"by ID":           {all, []string{otherSwitch.ID}, otherSwitch.ID, nil},
		"the second name": {all, []string{"eth0", "outside"}, otherSwitch.ID, nil},
		"unknown":         {all, []string{"eth0"}, "", ErrSwitch},
		"unknown, only":   {[]vmSwitch{otherSwitch}, []string{"eth0"}, "", ErrSwitch},
		"ambiguous name":  {[]vmSwitch{otherSwitch, twin}, []string{"outside"}, "", ErrSwitch},
		"no default":      {[]vmSwitch{otherSwitch, twin}, nil, "", ErrSwitch},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := selectSwitch(tt.all, tt.wanted)
			if !errors.Is(err, tt.err) || got.ID != tt.want {
				t.Errorf("got %q, %v; want %q, %v", got.ID, err, tt.want, tt.err)
			}
		})
	}
}

func TestPickAddress(t *testing.T) {
	for _, tt := range []struct {
		in   []string
		want string
	}{
		{nil, ""},
		{[]string{"fe80::1", "169.254.1.2", "127.0.0.1", "0.0.0.0", "::", "224.0.0.1", "255.255.255.255"}, ""},
		{[]string{"2001:db8::5", "10.1.2.3"}, "10.1.2.3"},
		{[]string{"fe80::1", "fd00::2", "2001:db8::5"}, "fd00::2"},
		{[]string{"::ffff:192.168.1.9"}, "192.168.1.9"},
		{[]string{"evil.example.com", "10.0.0.1 -oProxyCommand=x", "fd00::1%eth0", " 8.8.4.4 "}, "8.8.4.4"},
	} {
		if got := pickAddress(tt.in); got != tt.want {
			t.Errorf("pickAddress(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestPlainError(t *testing.T) {
	xml := "#< CLIXML\r\n<Objs><S S=\"progress\">x</S><S S=\"Error\">it &lt;broke&gt;_x000D__x000A_</S></Objs>"
	if got := plainError(xml); got != "it <broke>" {
		t.Errorf("%q", got)
	}
	if got := plainError(" plain \n"); got != "plain" {
		t.Errorf("%q", got)
	}
}

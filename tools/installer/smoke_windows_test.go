package main

import (
	"encoding/binary"
	"os"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"
)

// state is a user with that Path, or none when kind is 0.
func state(path string, kind uint32) userState {
	s := userState{installFolder: `C:\vgo`, pathType: kind}
	if kind != 0 {
		for _, u := range utf16.Encode([]rune(path + "\x00")) {
			s.path = binary.LittleEndian.AppendUint16(s.path, u)
		}
	}
	return s
}

func TestComparePath(t *testing.T) {
	for _, c := range []struct {
		name        string
		before, now userState
		ok          bool
	}{
		{"the same", state(`C:\a;`, registry.SZ), state(`C:\a;`, registry.SZ), true},
		{"the last semicolon is gone", state(`C:\a;`, registry.SZ), state(`C:\a`, registry.SZ), true},
		{"a semicolon more", state(`C:\a`, registry.SZ), state(`C:\a;`, registry.SZ), false},
		{"an entry lost", state(`C:\a;C:\b;`, registry.SZ), state(`C:\a`, registry.SZ), false},
		{"type changed", state(`C:\a;`, registry.EXPAND_SZ), state(`C:\a`, registry.SZ), false},
		{"Path left behind", state("", 0), state("", registry.SZ), false},
	} {
		if err := c.before.compare(c.now); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestCheckPathAdded(t *testing.T) {
	for _, c := range []struct {
		name        string
		before, now userState
		ok          bool
	}{
		{"added", state(`%A%;C:\é`, registry.EXPAND_SZ), state(`%A%;C:\é;C:\vgo\`, registry.EXPAND_SZ), true},
		{"added after a semicolon", state(`C:\a;`, registry.SZ), state(`C:\a;C:\vgo\`, registry.SZ), true},
		{"there was no Path", state("", 0), state(`C:\vgo\`, registry.SZ), true},
		{"not added", state(`C:\a`, registry.SZ), state(`C:\a`, registry.SZ), false},
		{"added twice", state(`C:\a`, registry.SZ), state(`C:\a;C:\vgo\;C:\vgo\`, registry.SZ), false},
		{"another entry lost", state(`C:\a;C:\b`, registry.SZ), state(`C:\a;C:\vgo\`, registry.SZ), false},
		{"type changed", state(`%A%`, registry.EXPAND_SZ), state(`%A%;C:\vgo\`, registry.SZ), false},
	} {
		if err := c.before.checkPathAdded(c.now); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestUpgradeCodeIsTheOneInTheSource(t *testing.T) {
	b, err := os.ReadFile("vgo.wxs")
	if err != nil {
		t.Fatal(err)
	}
	if want := `UpgradeCode="` + strings.Trim(upgradeCode, "{}") + `"`; !strings.Contains(string(b), want) {
		t.Errorf("vgo.wxs does not contain %s", want)
	}
}

func TestNextVersion(t *testing.T) {
	if got, err := nextVersion("0.0.9"); err != nil || got != "0.0.10" {
		t.Errorf("nextVersion = %q, %v", got, err)
	}
	if got, err := nextVersion("0.0.65535"); err == nil {
		t.Errorf("nextVersion = %q, want an error", got)
	}
}

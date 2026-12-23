package syncedfolder

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
)

// The tests here use the real Windows PowerShell and change nothing.

func realShares(t *testing.T) smbHost {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("needs Windows PowerShell")
	}
	host, err := (Options{Platform: platform.Host(), Runner: process.Exec{}}).smbHost()
	if err != nil {
		t.Skip(err)
	}
	return host
}

// Windows refuses a program with more than 32767 characters of arguments.
func TestScriptFitsOnACommandLine(t *testing.T) {
	if n := len(encodeCommand(smbScript)); n > 30000 {
		t.Errorf("the script needs %d characters", n)
	}
	for _, r := range smbScript {
		if r > 126 {
			t.Fatalf("the script holds %q", r)
		}
	}
}

func TestScriptParses(t *testing.T) {
	realShares(t)
	const parse = `$e = $null; $t = $null
$text = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadToEnd()))
[void][Management.Automation.Language.Parser]::ParseInput($text, [ref]$t, [ref]$e)
$e | ForEach-Object { $_.Message }`
	cmd := exec.CommandContext(t.Context(), powershell, "-NoProfile", "-NonInteractive", "-EncodedCommand", encodeCommand(parse))
	cmd.Stdin = strings.NewReader(base64.StdEncoding.EncodeToString([]byte(smbScript)))
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "" {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestRealWindowsAnswers(t *testing.T) {
	host := realShares(t)
	shares, err := host.list(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := findShare(shares, "IPC$"); !ok {
		t.Errorf("no IPC$ in %d shares", len(shares))
	}
	// Removing what is not there and making nothing changes nothing.
	if err := host.change(t.Context(), "vgo test", []string{"vgo-is-not-there*"}, nil); err != nil {
		t.Errorf("change: %v", err)
	}
	// The account is looked at before anything is made.
	err = host.change(t.Context(), "vgo test", nil,
		[]newShare{{Name: "vgo-test-none", Path: t.TempDir(), User: "vgo no such; \"$user\""}})
	if !errors.Is(err, ErrSMBShare) || !strings.Contains(err.Error(), "no account named 'vgo no such; \"$user\"'") {
		t.Errorf("an unknown account: %v", err)
	}
}

// TestRealWindowsShare makes and removes a share, which only an administrator
// may.
func TestRealWindowsShare(t *testing.T) {
	host := realShares(t)
	if admin, err := platform.Host().IsAdmin(); err != nil || !admin {
		t.Skipf("needs administrator rights (%v)", err)
	}
	dir := filepath.Join(t.TempDir(), "a 'b' é")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	name, mark := "vgo-test-"+tag(dir), "vgo "+tag(dir)
	t.Cleanup(func() {
		if err := host.change(context.WithoutCancel(t.Context()), mark, []string{name}, nil); err != nil {
			t.Error(err)
		}
	})
	user := os.Getenv("USERDOMAIN") + `\` + os.Getenv("USERNAME")
	if err := host.change(t.Context(), mark, nil, []newShare{{Name: name, Path: dir, User: user}}); err != nil {
		t.Fatal(err)
	}
	find := func() (hostShare, bool) {
		all, err := host.list(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return findShare(all, name)
	}
	if got, ok := find(); !ok || got.Path != dir || got.Description != mark {
		t.Errorf("share %+v", got)
	}
	// Another machine of vgo does not take it away.
	if err := host.change(t.Context(), "vgo other", []string{name}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := find(); !ok {
		t.Error("removed for another mark")
	}
	if err := host.change(t.Context(), mark, []string{name}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := find(); ok {
		t.Error("still there")
	}
}

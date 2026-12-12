package keys

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// assertProtected checks that the current user owns the file and is the only one
// the access list names, and that nothing is inherited.
func assertProtected(t *testing.T, path string) {
	t.Helper()
	token, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	if !owner.Equals(token.User.Sid) {
		t.Errorf("%s is owned by %s", path, owner)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Errorf("%s still inherits access: %s", path, sd)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if acl.AceCount != 1 {
		t.Fatalf("%s has %d entries: %s", path, acl.AceCount, sd)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(acl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	if sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)); !sid.Equals(token.User.Sid) {
		t.Errorf("%s gives access to %s", path, sid)
	}
}

// TestOpenSSHAcceptsProtectedKey asks Windows' own OpenSSH, which refuses keys
// that others can read, before and after Protect.
func TestOpenSSHAcceptsProtectedKey(t *testing.T) {
	keygen := filepath.Join(os.Getenv("SystemRoot"), "System32", "OpenSSH", "ssh-keygen.exe")
	if _, err := os.Stat(keygen); err != nil {
		t.Skip("OpenSSH for Windows is not installed")
	}
	pair, err := Generate("ed25519")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, pair.Private, 0o600); err != nil {
		t.Fatal(err)
	}
	// Everyone may read it: OpenSSH must object, or the test shows nothing.
	everyone := exec.Command("icacls", path, "/grant", "*S-1-1-0:R")
	if out, err := everyone.CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v: %s", err, out)
	}
	read := func() (string, error) {
		out, err := exec.Command(keygen, "-y", "-P", "", "-f", path).CombinedOutput()
		return string(out), err
	}
	if out, err := read(); err == nil {
		t.Fatalf("ssh-keygen accepts a key that everyone can read: %s", out)
	}
	if err := Protect(path); err != nil {
		t.Fatal(err)
	}
	out, err := read()
	if err != nil {
		t.Fatalf("ssh-keygen refuses the protected key: %v: %s", err, out)
	}
	if !strings.HasPrefix(out, strings.Join(strings.Fields(pair.Public)[:2], " ")) {
		t.Errorf("ssh-keygen read %q, want %q", out, pair.Public)
	}
	assertProtected(t, path)
}

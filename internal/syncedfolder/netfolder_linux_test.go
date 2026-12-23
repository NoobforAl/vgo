package syncedfolder

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/guest"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

// The tests here use the real NFS server, sudo and mount of this computer, and
// a real Samba. "make test-netfolders-docker" runs them in a container; they
// change /etc/exports and must not run anywhere else.

// shell is a machine that is a network namespace of this computer. It takes a
// script on its standard input, as the shell behind SSH does.
type shell struct {
	core.Communicator // unused methods

	t     *testing.T
	enter []string
}

func (s shell) Execute(ctx context.Context, c core.GuestCommand) (int, error) {
	args := append([]string{"sudo"}, s.enter...)
	if !c.Sudo {
		args = append(args, "sudo", "-u", "#1000")
	}
	args = append(args, "sh")
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	var said strings.Builder
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(c.Line), c.Stdout, c.Stderr
	if c.Stderr == nil {
		cmd.Stderr = &said
	} else {
		cmd.Stderr = io.MultiWriter(c.Stderr, &said)
	}
	err := cmd.Run()
	var status *exec.ExitError
	if errors.As(err, &status) {
		s.t.Logf("status %d: %.200s\n%s", status.ExitCode(), c.Line, said.String())
		return status.ExitCode(), nil
	}
	return 0, err
}

func (s shell) sh(line string) string {
	s.t.Helper()
	var out strings.Builder
	status, err := s.Execute(context.WithoutCancel(s.t.Context()), core.GuestCommand{Line: line, Sudo: true, Stdout: &out})
	if err != nil || status != 0 {
		s.t.Fatalf("%s: status %d, %v\n%s", line, status, err, out.String())
	}
	return strings.TrimSpace(out.String())
}

func realGuest(t *testing.T, c core.Communicator) core.Guest {
	t.Helper()
	g, err := guest.Detect(t.Context(), c, "")
	if err != nil {
		t.Fatal(err)
	}
	return g
}

const (
	hostAddress  = "10.77.0.1"
	guestAddress = "10.77.0.2"
)

func TestRealNFS(t *testing.T) {
	if os.Getenv("VGO_TEST_NFS") == "" {
		t.Skip("set VGO_TEST_NFS in a container made for it")
	}
	here := shell{t: t}
	machine := shell{t: t, enter: []string{"nsenter", "--net=/run/netns/machine"}}
	here.sh("cp /etc/exports /tmp/exports.before")

	h, inner, o := setup(t, &remote.Programs{}, "virtualbox",
		`config.vm.synced_folder "s r#c é (x)", "/mnt/one two", type: "nfs", create: true`,
		`config.vm.synced_folder "src", "/mnt/two", type: "nfs"`,
		`config.vm.synced_folder "src/sub", "/mnt/two/sub", type: "nfs", create: true, linux__nfs_options: ["ro", "all_squash"]`,
		`config.vm.synced_folder ".", "/vagrant", disabled: true`)
	host := platform.Host()
	o.Platform.IsAdmin, o.Platform.Owner, o.Runner = host.IsAdmin, host.Owner, process.Exec{}
	s := newManager(o)
	m := nfsMachine{inner, &addressed{id: "real-1", addresses: core.NFSAddresses{Host: hostAddress, Machine: []string{guestAddress}}}}
	target := core.FolderTarget{Machine: m, Communicator: machine, Guest: realGuest(t, machine)}
	t.Cleanup(func() { here.sh("umount -a -t nfs,nfs4; true") })

	if err := s.Check(m); err != nil {
		t.Fatal(err)
	}
	if err := s.Prepare(t.Context(), m, sharesOf{}); err != nil {
		t.Fatal(err)
	}
	if err := s.Enable(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	t.Log(here.sh("cat /etc/exports; cat /var/lib/nfs/etab; cat /proc/mounts | grep nfs"))

	// Root of the machine writes with the rights of the owner of the directory.
	machine.sh("echo hello > '/mnt/one two/made'")
	made := filepath.Join(h.Root, "s r#c é (x)", "made")
	data, err := os.ReadFile(made)
	if err != nil || string(data) != "hello\n" {
		t.Errorf("read %q, %v", data, err)
	}
	if uid, _, err := host.Owner(made); err != nil || int(uid) != os.Getuid() {
		t.Errorf("belongs to %d, %v", uid, err)
	}
	if got := machine.sh("cat /mnt/two/file"); got != "x" {
		t.Errorf("read %q", got)
	}
	if got := machine.sh("touch /mnt/two/sub/x 2>&1 || true"); !strings.Contains(got, "Read-only") {
		t.Errorf("a read-only export took a file: %q", got)
	}
	// The address of the machine is the only one that gets in.
	if got := here.sh("mkdir -p /mnt/no && mount -t nfs -o vers=3,nolock " + hostAddress + ":" + h.Root + "/src /mnt/no 2>&1 || true"); !strings.Contains(got, "denied") {
		t.Errorf("another computer: %q", got)
	}

	// Again, as "vgo reload" does: mounted already, and nothing to change.
	exports := here.sh("cat /etc/exports")
	if err := s.Enable(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	if got := here.sh("cat /etc/exports"); got != exports {
		t.Errorf("exports changed:\n%s", got)
	}

	here.sh("umount /mnt/two/sub '/mnt/one two' /mnt/two")
	if err := s.Cleanup(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	here.sh("cmp /etc/exports /tmp/exports.before")
	if got := here.sh("cat /var/lib/nfs/etab"); strings.Contains(got, guestAddress) {
		t.Errorf("still served:\n%s", got)
	}
}

type sharesOf struct{}

func (sharesOf) SetShares(context.Context, []core.Share) error { return nil }

// TestRealSMB mounts a share of Samba, which stands for Windows: the shares are
// not made by vgo here, and the script for Windows is faked.
func TestRealSMB(t *testing.T) {
	name := os.Getenv("VGO_TEST_SMB")
	if name == "" {
		t.Skip("set VGO_TEST_SMB to a share in a container made for it")
	}
	s, m, w, _, _ := smbSetup(t, true,
		`config.vm.synced_folder "src", "/mnt/smb one", type: "smb", smb_id: "`+name+`", smb_username: "tester",
    smb_password: "p'w,$(x) \"q\"", owner: "nobody", mount_options: ["dir_mode=0750"]`)
	w.password = `p'w,$(x) "q"`
	s.addresses = func() ([]string, error) { return []string{"10.255.255.1", hostAddress}, nil }
	here := shell{t: t}
	target := core.FolderTarget{Machine: m, Communicator: here, Guest: realGuest(t, here)}
	t.Cleanup(func() { here.sh("umount -a -t cifs,smb3; true") })
	if err := s.Enable(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	t.Log(here.sh("grep cifs /proc/mounts"))
	uid := here.sh("id -u nobody")
	if got := here.sh("echo hello > '/mnt/smb one/made' && stat -c '%u %a' '/mnt/smb one' && cat '/mnt/smb one/made'"); got != uid+" 750\nhello" {
		t.Errorf("in the share: %q", got)
	}
	// What the wrapper around mount.cifs saw.
	if got := here.sh("cat /tmp/credentials.seen"); got != "600 0" {
		t.Errorf("mode and owner of the credentials: %q", got)
	}
	if got := here.sh("ls /etc | grep smb_creds || true"); got != "" {
		t.Errorf("left behind: %s", got)
	}
	if err := s.Enable(t.Context(), target); err != nil {
		t.Errorf("a second time: %v", err)
	}

	here.sh("umount '/mnt/smb one'")
	bad := core.SMBMount{Host: hostAddress, Share: name, GuestPath: "/mnt/bad", Username: "tester", Options: []string{"vers=3.0"}}
	bad.Password = secrets.NewSecret([]byte("wrong"))
	err := target.Guest.(core.SMBMounter).MountSMB(t.Context(), here, bad)
	if !errors.Is(err, guest.ErrSMBMount) || !strings.Contains(err.Error(), "error(13)") || strings.Contains(err.Error(), "wrong\n") {
		t.Errorf("a wrong password: %v", err)
	}
	if got := here.sh("ls /etc | grep smb_creds || true"); got != "" {
		t.Errorf("left behind: %s", got)
	}
}

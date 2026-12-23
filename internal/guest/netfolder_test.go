package guest

import (
	"errors"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/secrets"
)

func onLinux(name string) guest { return newLinux(name) }

func secret(t *testing.T, text string) *secrets.Secret {
	t.Helper()
	s := secrets.NewSecret([]byte(text))
	t.Cleanup(s.Destroy)
	return s
}

func smbMount(t *testing.T, change func(*core.SMBMount)) core.SMBMount {
	t.Helper()
	m := core.SMBMount{
		Host: "10.0.0.1", Share: "vgo-1", GuestPath: "/data", Username: "me", Domain: "office",
		Password: secret(t, `p'w,$(x) "q"`), Options: []string{"vers=3.0", "mfsymlinks,ro"},
	}
	if change != nil {
		change(&m)
	}
	return m
}

func TestMountNFS(t *testing.T) {
	m := core.NFSMount{Host: "192.168.56.1", HostPath: "/home/me/it's here", GuestPath: "/data", Options: []string{"vers=3", "rw,tcp"}}
	c := machine(t)
	if err := onLinux(Debian).MountNFS(t.Context(), c, m); err != nil {
		t.Fatal(err)
	}
	if len(c.asked) != 3 || c.asked[1] !=
		`sudo: mount -t nfs -o 'vers=3,rw,tcp,retry=0' '192.168.56.1:/home/me/it'\''s here' '/data'` {
		t.Errorf("asked %q", c.asked)
	}

	// Mounted already, as after a provisioner that did not reboot.
	c = machine(t, rule{when: "readlink", stdout: "/data\n192.168.56.1:/home/me/it's\\040here /data nfs rw 0 0\n"})
	if err := onLinux(Debian).MountNFS(t.Context(), c, m); err != nil || len(c.asked) != 1 {
		t.Errorf("mounted again: %v, %q", err, c.asked)
	}
	// Another one is there.
	c = machine(t, rule{when: "readlink", stdout: "/data\n192.168.56.1:/old /data nfs4 rw 0 0\n"})
	if err := onLinux(Debian).MountNFS(t.Context(), c, m); err != nil || c.asked[1] != "sudo: umount '/data'" {
		t.Errorf("over another: %v, %q", err, c.asked)
	}
}

func TestMountNFSFailures(t *testing.T) {
	m := core.NFSMount{Host: "fe80::1", HostPath: "/x", GuestPath: "/data"}
	c := machine(t, rule{when: "mount -t nfs", status: 32, stderr: "mount.nfs: access denied by server\n"})
	err := onLinux(Debian).MountNFS(t.Context(), c, m)
	if !errors.Is(err, ErrNFSMount) || !strings.Contains(err.Error(), "'[fe80::1]:/x'") || len(c.asked) != 2 {
		t.Errorf("refused: %v, %q", err, c.asked)
	}
	c = machine(t, rule{when: "mount -t nfs", status: 32, stderr: "No route to host"})
	if err := onLinux(Debian).MountNFS(t.Context(), c, m); !errors.Is(err, ErrNFSMount) || len(c.asked) != 1+mountAttempts {
		t.Errorf("unreachable: %v, %d commands", err, len(c.asked))
	}
	for name, bad := range map[string]core.NFSMount{
		"root":         {Host: "1.2.3.4", HostPath: "/x", GuestPath: "/"},
		"option host":  {Host: "-o", HostPath: "/x", GuestPath: "/a"},
		"relative":     {Host: "1.2.3.4", HostPath: "x", GuestPath: "/a"},
		"line break":   {Host: "1.2.3.4", HostPath: "/x\n/y", GuestPath: "/a"},
		"mount option": {Host: "1.2.3.4", HostPath: "/x", GuestPath: "/a", Options: []string{"ro\nrw"}},
	} {
		c := machine(t)
		if err := onLinux(Debian).MountNFS(t.Context(), c, bad); !errors.Is(err, ErrSharedFolder) || len(c.asked) != 0 {
			t.Errorf("%s: %v, %q", name, err, c.asked)
		}
	}
}

func TestMountSMB(t *testing.T) {
	ids := []rule{{when: "id -u", stdout: "1000\n"}, {when: "id -g", stdout: "1001\n"}}
	c := machine(t, ids...)
	if err := onLinux(Debian).MountSMB(t.Context(), c, smbMount(t, nil)); err != nil {
		t.Fatal(err)
	}
	script := c.asked[3]
	for _, want := range []string{
		"umask 077", `f=$(mktemp /etc/smb_creds_vgo.XXXXXX)`, `trap 'rm -f "$f"' EXIT`,
		`printf '%s\n' 'username=me' 'password=p'\''w,$(x) "q"' 'domain=office' > "$f"`,
		`mount.cifs '//10.0.0.1/vgo-1' '/data' -o "credentials=$f",'vers=3.0,mfsymlinks,ro,uid=1000,gid=1001'`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("the script lacks %s:\n%s", want, script)
		}
	}

	c = machine(t, append(ids, rule{when: "mount.cifs", status: 32, stderr: "mount error(13): Permission denied"})...)
	err := onLinux(Debian).MountSMB(t.Context(), c, smbMount(t, nil))
	if !errors.Is(err, ErrSMBMount) || strings.Contains(err.Error(), "p'") || len(c.asked) != 4 {
		t.Errorf("refused: %v after %d commands", err, len(c.asked))
	}
}

func TestMountSMBRefuses(t *testing.T) {
	for name, change := range map[string]func(*core.SMBMount){
		"host":           func(m *core.SMBMount) { m.Host = "a/b" },
		"share":          func(m *core.SMBMount) { m.Share = "a/../b" },
		"user":           func(m *core.SMBMount) { m.Username = "me\npassword=x" },
		"password":       func(m *core.SMBMount) { m.Password = secret(t, "a\nusername=root") },
		"no password":    func(m *core.SMBMount) { m.Password = nil },
		"a second login": func(m *core.SMBMount) { m.Options = []string{"ro,password=x"} },
		"owner":          func(m *core.SMBMount) { m.Owner = "-x" },
		"uid":            func(m *core.SMBMount) { m.Options = []string{"uid=me"} },
	} {
		c := machine(t, rule{when: "id -", stdout: "1\n"})
		if err := onLinux(Debian).MountSMB(t.Context(), c, smbMount(t, change)); !errors.Is(err, ErrSharedFolder) {
			t.Errorf("%s: %v", name, err)
		}
		if asked := strings.Join(c.asked, "\n"); strings.Contains(asked, "mount.cifs") {
			t.Errorf("%s: asked %s", name, asked)
		}
	}
}

func TestInstallClients(t *testing.T) {
	missing := rule{when: "command -v mount.", status: 1}
	for name, want := range map[string]string{
		Alpine: "apk add --update-cache cifs-utils", Ubuntu: "install cifs-utils", Rocky: "dnf -y install cifs-utils",
		Amazon: "yum -y install cifs-utils", SUSE: "zypper -n install cifs-utils", Arch: "pacman -S --noconfirm cifs-utils",
		// Made from a Debian and an Ubuntu.
		Kali: "install cifs-utils", Mint: "install cifs-utils",
	} {
		c := machine(t, missing)
		if err := onLinux(name).InstallSMB(t.Context(), c); err != nil || len(c.asked) != 2 || !strings.Contains(c.asked[1], want) {
			t.Errorf("%s: %v, %q", name, err, c.asked)
		}
	}
	c := machine(t)
	if err := onLinux(Debian).InstallNFS(t.Context(), c); err != nil || len(c.asked) != 1 {
		t.Errorf("installed already: %v, %q", err, c.asked)
	}
	if err := onLinux(Linux).InstallNFS(t.Context(), machine(t, missing)); !errors.Is(err, ErrClientMissing) {
		t.Errorf("an unknown Linux: %v", err)
	}
}

func TestReachableHost(t *testing.T) {
	g := onLinux(Debian)
	c := machine(t, rule{when: "10.0.0.1", status: 1})
	got, err := g.ReachableHost(t.Context(), c, []string{"10.0.0.1", "; reboot", "10.0.0.2", "10.0.0.3"})
	if err != nil || got != "10.0.0.2" || len(c.asked) != 2 {
		t.Errorf("got %q, %v after %q", got, err, c.asked)
	}
	if got, err := g.ReachableHost(t.Context(), machine(t, rule{when: "ping", status: 1}), []string{"10.0.0.1"}); err != nil || got != "" {
		t.Errorf("none answers: %q, %v", got, err)
	}
}

package ftp

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/push"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

func value[T any](v T) config.Value[T] { return config.Value[T]{State: config.Set, V: v} }

// write makes files under root; names use "/".
func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// testEnv is a project in a new directory, with a home of its own.
func testEnv(t *testing.T, files map[string]string) (push.Env, *uitest.Recorder, string) {
	t.Helper()
	root, home := t.TempDir(), t.TempDir()
	write(t, root, files)
	rec := &uitest.Recorder{}
	return push.Env{
		Root: root, UI: rec,
		Platform: platform.Platform{
			OS:          runtime.GOOS,
			LookupEnv:   func(string) (string, bool) { return "", false },
			UserHomeDir: func() (string, error) { return home, nil },
		},
	}, rec, home
}

func settings(addr string) config.FTPPush {
	return config.FTPPush{
		Host: value(addr), Username: value("u"), Password: value(testPassword),
		Destination: value("site"), Dir: value("."), Passive: value(true), Secure: value(false),
	}
}

func selected(t *testing.T, env push.Env, cfg config.FTPPush) ([]string, []string) {
	t.Helper()
	files, skipped, err := selectFiles(env, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range files {
		names = append(names, f.remote)
	}
	return names, skipped
}

var tree = map[string]string{
	"index.html": "home", "sub/page.html": "page", "sub/debug.log": "log", "tmp/x": "x",
	".env": "dot", ".git/config": "git", "sub/.git/HEAD": "head", ".vgo/machines/key": "private",
	".vagrant/key": "private",
}

func TestSelect(t *testing.T) {
	tests := []struct {
		name string
		set  func(*config.FTPPush)
		want []string
	}{
		{"all but state", func(*config.FTPPush) {}, []string{".env", "index.html", "sub/debug.log", "sub/page.html", "tmp/x"}},
		{"exclude", func(c *config.FTPPush) { c.Exclude = value([]string{"*.log", "tmp/", ".env"}) },
			[]string{"index.html", "sub/page.html"}},
		{"exclude a directory", func(c *config.FTPPush) { c.Exclude = value([]string{"sub"}) },
			[]string{".env", "index.html", "tmp/x"}},
		{"dir", func(c *config.FTPPush) { c.Dir = value("sub") }, []string{"debug.log", "page.html"}},
		{"include outside dir", func(c *config.FTPPush) {
			c.Dir, c.Include = value("sub"), value([]string{"../index.html", "../tmp"})
		}, []string{"debug.log", "index.html", "page.html", "tmp/x"}},
		{"include pattern", func(c *config.FTPPush) {
			c.Dir, c.Include = value("tmp"), value([]string{"../**/*.{html,htm}"})
		}, []string{"index.html", "sub/page.html", "x"}},
		{"excludes apply to includes", func(c *config.FTPPush) {
			c.Dir, c.Include, c.Exclude = value("sub"), value([]string{"../tmp"}), value([]string{"*/tmp/*"})
		}, []string{"debug.log", "page.html"}},
		{"state is never included", func(c *config.FTPPush) {
			c.Dir, c.Include = value("sub"), value([]string{"../.git", "../.vgo/machines/key"})
		}, []string{"debug.log", "page.html"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, _, _ := testEnv(t, tree)
			cfg := settings("h")
			tt.set(&cfg)
			if got, _ := selected(t, env, cfg); !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSelectOutsideTheProject(t *testing.T) {
	outside := t.TempDir()
	write(t, outside, map[string]string{"lib/a.js": "a", "one.txt": "1"})
	env, _, _ := testEnv(t, map[string]string{"index.html": "home"})
	cfg := settings("h")
	cfg.Include = value([]string{filepath.Join(outside, "lib"), filepath.ToSlash(filepath.Join(outside, "*.txt"))})
	got, _ := selected(t, env, cfg)
	if want := []string{"index.html", "lib/a.js", "one.txt"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSelectErrorsAndWarnings(t *testing.T) {
	env, _, _ := testEnv(t, map[string]string{"a": "1", "other/a": "2", "dist/b": "3"})
	cfg := settings("h")
	cfg.Include = value([]string{"nothing", "none/*.x"})
	if _, skipped := selected(t, env, cfg); len(skipped) != 2 || !strings.Contains(skipped[0], "matches nothing") {
		t.Errorf("skipped = %q", skipped)
	}

	cfg = settings("h")
	cfg.Dir = value("missing")
	if _, _, err := selectFiles(env, cfg); !errors.Is(err, ErrDirectory) {
		t.Errorf("missing dir: %v", err)
	}
	cfg.Dir = value("a")
	if _, _, err := selectFiles(env, cfg); !errors.Is(err, ErrDirectory) {
		t.Errorf("a file as dir: %v", err)
	}

	outside := t.TempDir()
	write(t, outside, map[string]string{"a": "other"})
	cfg = settings("h")
	cfg.Include = value([]string{filepath.Join(outside, "a")})
	if _, _, err := selectFiles(env, cfg); !errors.Is(err, ErrSameName) {
		t.Errorf("two files of one name: %v", err)
	}
}

// link makes a link to a directory or file, or skips where the system does not
// let this user make one.
func link(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Skipf("cannot make a symbolic link here: %v", err)
	}
}

func TestSelectLinks(t *testing.T) {
	outside := t.TempDir()
	write(t, outside, map[string]string{"secret": "s"})
	env, _, _ := testEnv(t, map[string]string{"site/a": "1", "shared/b": "2", ".vgo/key": "private"})
	at := func(name string) string { return filepath.Join(env.Root, filepath.FromSlash(name)) }

	link(t, filepath.Join(outside, "secret"), at("site/out"))
	link(t, outside, at("site/outdir"))
	link(t, at("shared/b"), at("site/in"))
	link(t, at("shared"), at("site/indir"))
	link(t, at(".vgo/key"), at("site/key"))
	link(t, at("site/gone"), at("site/broken"))

	cfg := settings("h")
	cfg.Dir = value("site")
	got, skipped := selected(t, env, cfg)
	if want := []string{"a", "in"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	all := strings.Join(skipped, "\n")
	for _, want := range []string{
		"out: it is a link that leads out of the project", "outdir: it is a link that leads out",
		"indir: it is a link to a directory", "key: it leads into", "broken: it is a link and where",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("warnings lack %q:\n%s", want, all)
		}
	}

	link(t, outside, at("escape"))
	cfg.Dir = value("escape")
	if _, _, err := selectFiles(env, cfg); !errors.Is(err, ErrOutside) {
		t.Errorf("dir through a link: %v", err)
	}
	cfg.Dir, cfg.Include = value("site"), value([]string{"../escape/secret"})
	if _, _, err := selectFiles(env, cfg); !errors.Is(err, ErrOutside) {
		t.Errorf("include through a link: %v", err)
	}
}

// Windows lets any user make a junction, which is not a symbolic link to Go.
func TestSelectJunctions(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junctions are of Windows")
	}
	outside := t.TempDir()
	write(t, outside, map[string]string{"secret": "s"})
	env, _, _ := testEnv(t, map[string]string{"a": "1"})
	junction := filepath.Join(env.Root, "j")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, outside).CombinedOutput(); err != nil {
		t.Skipf("cannot make a junction: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = os.Remove(junction) })

	cfg := settings("h")
	got, skipped := selected(t, env, cfg)
	if !slices.Equal(got, []string{"a"}) || len(skipped) != 1 || !strings.Contains(skipped[0], "leads out of the project") {
		t.Errorf("got %q, skipped %q", got, skipped)
	}
	for _, include := range []string{"j", "j/secret", "j/*"} {
		cfg = settings("h")
		cfg.Include = value([]string{include})
		files, _, err := selectFiles(env, cfg)
		if include != "j/*" && !errors.Is(err, ErrOutside) {
			t.Errorf("include %q: %v", include, err)
		}
		if include == "j/*" && err == nil && len(files) != 1 {
			t.Errorf("include %q took %d files", include, len(files))
		}
	}
	cfg = settings("h")
	cfg.Dir = value("j")
	if _, _, err := selectFiles(env, cfg); !errors.Is(err, ErrOutside) {
		t.Errorf("dir: %v", err)
	}
}

func TestFTPUpload(t *testing.T) {
	server := newFakeFTP(t, nil)
	env, rec, _ := testEnv(t, map[string]string{"index.html": "home", "a/b/c.txt": strings.Repeat("x", 100_000), "empty": ""})
	if err := Run(context.Background(), env, settings(server.l.Addr().String())); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"/home/u/site/index.html": "home", "/home/u/site/a/b/c.txt": strings.Repeat("x", 100_000),
		"/home/u/site/empty": "",
	}
	if got := server.stored(); !maps.Equal(got, want) {
		t.Errorf("stored %v", slices.Collect(maps.Keys(got)))
	}
	if !strings.Contains(rec.Text("warn"), "not encrypted") {
		t.Errorf("no warning about FTP: %q", rec.Text("warn"))
	}
	if strings.Contains(rec.Text(), testPassword) {
		t.Error("the password was said")
	}
	// The library does not wait for the answer to QUIT, so the server may read
	// it a moment later.
	for deadline := time.Now().Add(5 * time.Second); !slices.Contains(server.received(), "QUIT"); {
		if time.Now().After(deadline) {
			t.Error("no goodbye")
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestFTPErrors(t *testing.T) {
	tests := []struct {
		name     string
		replies  map[string]string
		password string
		want     error
		text     string
	}{
		{"login", nil, "wrong-password", ErrFTPReply, "530 wrong"},
		{"mkdir", map[string]string{"MKD": "550 denied"}, testPassword, ErrFTPReply, "550 denied"},
		{"passive", map[string]string{"PASV": "500 no"}, testPassword, ErrFTPReply, "500 no"},
		{"nonsense passive", map[string]string{"PASV": "227 ok"}, testPassword, ErrFTPConnect, "PASV"},
		{"store", map[string]string{"STOR": "552 quota"}, testPassword, ErrFTPReply, "552 quota"},
		{"server closes", map[string]string{"USER": "421 later"}, testPassword, ErrFTPConnect, "later"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newFakeFTP(t, tt.replies)
			env, _, _ := testEnv(t, map[string]string{"a": "1"})
			cfg := settings(server.l.Addr().String())
			cfg.Password = value(tt.password)
			err := Run(context.Background(), env, cfg)
			if !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.text) {
				t.Fatalf("got %v", err)
			}
			if strings.Contains(err.Error(), tt.password) {
				t.Errorf("the error holds the password: %v", err)
			}
		})
	}
}

func TestFTPNoServerAndCancel(t *testing.T) {
	env, _, _ := testEnv(t, map[string]string{"a": "1"})
	l := listen(t)
	addr := l.Addr().String()
	_ = l.Close()
	if err := Run(context.Background(), env, settings(addr)); !errors.Is(err, ErrFTPConnect) {
		t.Errorf("closed port: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Run(ctx, env, settings(newFakeFTP(t, nil).l.Addr().String())); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestPasswordFileWarning(t *testing.T) {
	server := newFakeFTP(t, nil)
	env, rec, _ := testEnv(t, map[string]string{"Vagrantfile": "password"})
	cfg := settings(server.l.Addr().String())
	cfg.Password.Pos = source.Pos{File: filepath.Join(env.Root, "Vagrantfile"), Line: 1}
	if err := Run(context.Background(), env, cfg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.Text("warn"), "holds the password") {
		t.Errorf("warnings: %q", rec.Text("warn"))
	}
}

func TestAddressAndHelpers(t *testing.T) {
	for in, want := range map[string]string{
		"h": "h:21", "h:2121": "h:2121", "::1": "[::1]:21", "[::1]": "[::1]:21", "[::1]:5": "[::1]:5",
	} {
		if got := address(in, 21); got != want {
			t.Errorf("address(%q) = %q, want %q", in, got, want)
		}
	}
}

// trust writes the server's key into the known_hosts of home.
func trust(t *testing.T, home, addr string, key ssh.PublicKey) {
	t.Helper()
	write(t, home, map[string]string{".ssh/known_hosts": knownhosts.Line([]string{addr}, key) + "\n"})
}

func secureSettings(addr string) config.FTPPush {
	cfg := settings(addr)
	cfg.Secure = value(true)
	return cfg
}

var sftpTree = map[string]string{
	"index.html": "home", "a/b/big.bin": strings.Repeat("0123456789abcdef", 200_000), "empty": "",
}

func checkUploaded(t *testing.T, base string) {
	t.Helper()
	for name, content := range sftpTree {
		got, err := os.ReadFile(filepath.Join(base, filepath.FromSlash(name)))
		if err != nil || string(got) != content {
			t.Errorf("%s: %d bytes, %v", name, len(got), err)
		}
	}
}

func TestSFTPUpload(t *testing.T) {
	fake := &fakeSFTP{root: t.TempDir()}
	server := newSSHServer(t, nil, fake.serve)
	env, rec, home := testEnv(t, sftpTree)
	trust(t, home, server.addr, server.key)
	// Twice: the second finds the directories there.
	for range 2 {
		if err := Run(context.Background(), env, secureSettings(server.addr)); err != nil {
			t.Fatal(err)
		}
	}
	checkUploaded(t, filepath.Join(fake.root, "site"))
	if strings.Contains(rec.Text("warn"), "not encrypted") || strings.Contains(rec.Text(), testPassword) {
		t.Errorf("said: %s", rec.Text())
	}
}

// The client is also tried against the server of OpenSSH, where there is one.
func TestSFTPAgainstOpenSSH(t *testing.T) {
	program := openSSHServer()
	if program == "" {
		t.Skip("no sftp-server on this computer")
	}
	dir := t.TempDir()
	server := newSSHServer(t, nil, func(c io.ReadWriteCloser) {
		cmd := exec.Command(program)
		cmd.Dir = dir
		cmd.Stdout = c
		in, err := cmd.StdinPipe()
		if err != nil || cmd.Start() != nil {
			return
		}
		_, _ = io.Copy(in, c)
		_ = in.Close()
		_ = cmd.Wait()
	})
	env, _, home := testEnv(t, sftpTree)
	trust(t, home, server.addr, server.key)
	cfg := secureSettings(server.addr)
	for range 2 {
		if err := Run(context.Background(), env, cfg); err != nil {
			t.Fatal(err)
		}
	}
	checkUploaded(t, filepath.Join(dir, "site"))
}

func TestSFTPKeyLogin(t *testing.T) {
	env, _, home := testEnv(t, map[string]string{"a": "1"})
	public, private := newKeyPair(t)
	fake := &fakeSFTP{root: t.TempDir()}
	server := newSSHServer(t, public, fake.serve)
	trust(t, home, server.addr, server.key)
	cfg := secureSettings(server.addr)
	cfg.Password = config.Value[string]{}

	if err := Run(context.Background(), env, cfg); !errors.Is(err, ErrNoCredentials) {
		t.Errorf("no key: %v", err)
	}
	write(t, home, map[string]string{".ssh/id_ed25519": private})
	if err := Run(context.Background(), env, cfg); err != nil {
		t.Fatal(err)
	}
}

func newKeyPair(t *testing.T) (ssh.PublicKey, string) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		t.Fatal(err)
	}
	sshPublic, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return sshPublic, string(pem.EncodeToMemory(block))
}

func newRSAKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	public, err := ssh.NewPublicKey(&private.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return public
}

func TestSFTPHostKeys(t *testing.T) {
	fake := &fakeSFTP{root: t.TempDir()}
	server := newSSHServer(t, nil, fake.serve)
	run := func(known string) error {
		env, _, home := testEnv(t, map[string]string{"a": "1"})
		if known != "" {
			write(t, home, map[string]string{".ssh/known_hosts": known})
		}
		return Run(context.Background(), env, secureSettings(server.addr))
	}
	_, port, err := net.SplitHostPort(server.addr)
	if err != nil {
		t.Fatal(err)
	}

	err = run("")
	if !errors.Is(err, ErrUnknownHost) || !strings.Contains(err.Error(), ssh.FingerprintSHA256(server.key)) ||
		!strings.Contains(err.Error(), "sftp -P "+port+" USER@127.0.0.1") {
		t.Errorf("unknown host: %v", err)
	}

	other := newSigner(t).PublicKey()
	err = run(knownhosts.Line([]string{server.addr}, other) + "\n")
	if !errors.Is(err, ErrHostKeyChanged) || !strings.Contains(err.Error(), "ssh-keygen -R") ||
		!strings.Contains(err.Error(), "known_hosts:1") {
		t.Errorf("changed key: %v", err)
	}

	// Only a key of another type is known.
	rsaKey := newRSAKey(t)
	err = run(knownhosts.Line([]string{server.addr}, rsaKey) + "\n")
	if !errors.Is(err, ErrHostKeyChanged) || !strings.Contains(err.Error(), "no key of a known type") {
		t.Errorf("other type: %v", err)
	}

	err = run("@revoked * " + string(ssh.MarshalAuthorizedKey(server.key)))
	if !errors.Is(err, ErrHostKeyRevoked) {
		t.Errorf("revoked: %v", err)
	}

	if err = run("not a line\n"); !errors.Is(err, ErrKnownHosts) {
		t.Errorf("broken file: %v", err)
	}
	if entries, err := os.ReadDir(fake.root); err != nil || len(entries) != 0 {
		t.Errorf("something was uploaded: %v %v", entries, err)
	}
}

func TestSFTPErrors(t *testing.T) {
	fake := &fakeSFTP{root: t.TempDir(), refuseWrite: true}
	server := newSSHServer(t, nil, fake.serve)
	env, _, home := testEnv(t, map[string]string{"a": strings.Repeat("x", 2_000_000)})
	trust(t, home, server.addr, server.key)

	err := Run(context.Background(), env, secureSettings(server.addr))
	if !errors.Is(err, ErrSFTP) || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("refused write: %v", err)
	}
	cfg := secureSettings(server.addr)
	cfg.Password = value("wrong-password")
	err = Run(context.Background(), env, cfg)
	if !errors.Is(err, ErrSFTPConnect) || strings.Contains(err.Error(), "wrong-password") {
		t.Errorf("wrong password: %v", err)
	}
	cfg = secureSettings(server.addr)
	// A file where a directory must be made.
	write(t, fake.root, map[string]string{"block": ""})
	cfg.Destination = value("block/sub")
	if err = Run(context.Background(), env, cfg); !errors.Is(err, ErrSFTP) {
		t.Errorf("mkdir: %v", err)
	}
}

// A destination with a line break would add a command to the connection.
func TestFTPRefusesControlCharacters(t *testing.T) {
	server := newFakeFTP(t, nil)
	env, _, _ := testEnv(t, map[string]string{"a": "1"})
	cfg := settings(server.l.Addr().String())
	cfg.Destination = value("site\r\nDELE important")

	if err := Run(context.Background(), env, cfg); !errors.Is(err, ErrName) {
		t.Fatalf("got %v", err)
	}
	if got := server.received(); len(got) != 0 {
		t.Errorf("the server was sent %q", got)
	}
}

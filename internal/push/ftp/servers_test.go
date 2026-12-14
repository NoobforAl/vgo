package ftp

import (
	"bufio"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/pkg/sftp"

	"golang.org/x/crypto/ssh"
)

const testPassword = "s3cret-pass"

// listen opens a port of this computer only.
func listen(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

// fakeFTP is an FTP server that keeps what it is sent in memory.
type fakeFTP struct {
	l        net.Listener
	mu       sync.Mutex
	dirs     map[string]bool
	files    map[string]string
	commands []string
	// replies overrides the answer to a verb.
	replies map[string]string
}

func newFakeFTP(t *testing.T, replies map[string]string) *fakeFTP {
	t.Helper()
	f := &fakeFTP{
		l: listen(t), dirs: map[string]bool{"/": true, "/home/u": true}, files: map[string]string{},
		replies: replies,
	}
	go func() {
		for {
			conn, err := f.l.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	return f
}

func (f *fakeFTP) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	var data net.Listener
	defer func() {
		if data != nil {
			_ = data.Close()
		}
	}()
	say := func(line string) { _, _ = io.WriteString(conn, line+"\r\n") }
	// A reply of several lines, as real servers greet.
	say("220-Welcome\r\n to the fake\r\n220 ready")
	in := bufio.NewScanner(conn)
	for in.Scan() {
		line := in.Text()
		verb, arg, _ := strings.Cut(line, " ")
		f.mu.Lock()
		f.commands = append(f.commands, line)
		reply, forced := f.replies[verb]
		f.mu.Unlock()
		if forced {
			say(reply)
			continue
		}
		switch verb {
		case "USER":
			say("331 password")
		case "PASS":
			if arg != testPassword {
				say("530 wrong")
				continue
			}
			say("230 in")
		case "TYPE":
			say("200 ok")
		case "PWD":
			say(`257 "/home/u" is here`)
		case "CWD":
			f.mu.Lock()
			there := f.dirs[arg]
			f.mu.Unlock()
			if there {
				say("250 ok")
			} else {
				say("550 none")
			}
		case "MKD":
			f.mu.Lock()
			ok := f.dirs[path.Dir(arg)] && !f.dirs[arg]
			if ok {
				f.dirs[arg] = true
			}
			f.mu.Unlock()
			if ok {
				say(`257 made`)
			} else {
				say("550 no")
			}
		case "PASV":
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				say("425 no")
				continue
			}
			data = l
			port := l.Addr().(*net.TCPAddr).Port
			// A wrong address: only the port may be used.
			say(fmt.Sprintf("227 Entering Passive Mode (10,255,255,1,%d,%d).", port>>8, port&0xff))
		case "STOR":
			if data == nil {
				say("425 no")
				continue
			}
			say("150 go")
			d, err := data.Accept()
			if err != nil {
				return
			}
			content, err := io.ReadAll(d)
			_ = d.Close()
			_ = data.Close()
			data = nil
			f.mu.Lock()
			there := f.dirs[path.Dir(arg)]
			if err == nil && there {
				f.files[arg] = string(content)
			}
			f.mu.Unlock()
			if there {
				say("226 done")
			} else {
				say("553 no such directory")
			}
		case "QUIT":
			say("221 bye")
			return
		default:
			say("502 unknown")
		}
	}
}

func (f *fakeFTP) stored() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	maps.Copy(out, f.files)
	return out
}

func (f *fakeFTP) received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.commands)
}

// sshServer is an SSH server whose "sftp" subsystem is served by sftp.
type sshServer struct {
	addr string
	key  ssh.PublicKey
}

func newSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

// newSSHServer accepts the test password, and the key user if it is not nil.
func newSSHServer(t *testing.T, user ssh.PublicKey, sftp func(io.ReadWriteCloser)) *sshServer {
	t.Helper()
	host := newSigner(t)
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if string(password) != testPassword {
				return nil, errors.New("wrong password")
			}
			return nil, nil
		},
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if user == nil || string(key.Marshal()) != string(user.Marshal()) {
				return nil, errors.New("unknown key")
			}
			return nil, nil
		},
	}
	cfg.AddHostKey(host)
	l := listen(t)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go serveSSH(conn, cfg, sftp)
		}
	}()
	return &sshServer{addr: l.Addr().String(), key: host.PublicKey()}
}

func serveSSH(conn net.Conn, cfg *ssh.ServerConfig, sftp func(io.ReadWriteCloser)) {
	defer func() { _ = conn.Close() }()
	_, channels, requests, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for next := range channels {
		if next.ChannelType() != "session" {
			_ = next.Reject(ssh.UnknownChannelType, "no")
			continue
		}
		channel, reqs, err := next.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range reqs {
				ok := r.Type == "subsystem" && len(r.Payload) > 4 && string(r.Payload[4:]) == "sftp"
				_ = r.Reply(ok, nil)
				if ok {
					go func() {
						defer func() { _ = channel.Close() }()
						sftp(channel)
					}()
				}
			}
		}()
	}
}

// fakeSFTP is an SFTP server that writes into root. A client path "/a" or "a"
// is root/a.
type fakeSFTP struct {
	root string
	// refuseWrite makes every write fail.
	refuseWrite bool
}

func (s *fakeSFTP) path(name string) string {
	return filepath.Join(s.root, filepath.FromSlash(path.Clean("/"+name)))
}

func (s *fakeSFTP) serve(c io.ReadWriteCloser) {
	server := sftp.NewRequestServer(c, sftp.Handlers{FileGet: s, FilePut: s, FileCmd: s, FileList: s})
	// The client leaving ends it.
	_ = server.Serve()
	_ = server.Close()
}

// Fileread serves nothing: an upload reads no file.
func (s *fakeSFTP) Fileread(*sftp.Request) (io.ReaderAt, error) {
	return nil, sftp.ErrSSHFxOpUnsupported
}

type refusing struct{}

func (refusing) WriteAt([]byte, int64) (int, error) { return 0, sftp.ErrSSHFxPermissionDenied }

// Filewrite opens a file for writing.
func (s *fakeSFTP) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	f, err := os.OpenFile(s.path(r.Filepath), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	if s.refuseWrite {
		return refusing{}, f.Close()
	}
	return f, nil
}

// Filecmd makes directories.
func (s *fakeSFTP) Filecmd(r *sftp.Request) error {
	if r.Method != "Mkdir" {
		return sftp.ErrSSHFxOpUnsupported
	}
	return os.Mkdir(s.path(r.Filepath), 0o700)
}

type listing []os.FileInfo

func (l listing) ListAt(into []os.FileInfo, offset int64) (int, error) {
	if offset >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(into, l[offset:])
	if n < len(into) {
		return n, io.EOF
	}
	return n, nil
}

// Filelist answers what a path is.
func (s *fakeSFTP) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	if r.Method != "Stat" && r.Method != "Lstat" {
		return nil, sftp.ErrSSHFxOpUnsupported
	}
	info, err := os.Stat(s.path(r.Filepath))
	if err != nil {
		return nil, err
	}
	return listing{info}, nil
}

// openSSHServer finds the sftp-server of OpenSSH on this computer, so that the
// client is also tried against a server vgo did not write.
func openSSHServer() string {
	if found, err := exec.LookPath("sftp-server"); err == nil {
		return found
	}
	candidates := []string{
		"/usr/lib/openssh/sftp-server", "/usr/libexec/sftp-server", "/usr/libexec/openssh/sftp-server",
		"/usr/lib/ssh/sftp-server",
		`C:\Windows\System32\OpenSSH\sftp-server.exe`, `C:\Program Files\Git\usr\lib\ssh\sftp-server.exe`,
	}
	for _, name := range candidates {
		if info, err := os.Stat(name); err == nil && info.Mode().IsRegular() {
			return name
		}
	}
	return ""
}

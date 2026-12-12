package ssh

// An SSH server in this process, for tests. It runs what it is asked to with a
// real POSIX shell, in a home directory of its own, and accepts the keys of
// ~/.ssh/authorized_keys there, as sshd does.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	xssh "golang.org/x/crypto/ssh"
)

// posixShell finds the shell the server runs commands with.
func posixShell(t *testing.T) string {
	t.Helper()
	if path, err := exec.LookPath("sh"); err == nil {
		return path
	}
	if runtime.GOOS == "windows" {
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA") + `\Programs`} {
			path := filepath.Join(root, "Git", "bin", "sh.exe")
			if _, err := os.Stat(path); err == nil {
				return path
			}
		}
	}
	t.Skip("no POSIX shell to run commands with")
	return ""
}

type testServer struct {
	t        *testing.T
	sh       string
	home     string // the home directory of the SSH user
	listener net.Listener
	hostKey  xssh.Signer
	password string

	mu        sync.Mutex
	conns     []net.Conn
	users     []string
	methods   []string // accepted authentications
	offered   []string // every public key offered, as authorized_keys lines
	execs     []string
	scripts   []string
	envs      []string
	ptys      int
	pings     int
	agentAsks int
	keysFile  string // when set, read instead of authorized_keys

	// Faults and choices. Once a client has connected, change them with record.
	linger     bool // send the exit status and keep the channel open
	noStatus   bool // close the channel without an exit status
	killSignal string
	drop       func(script string) bool // close the TCP connection
	refuseEnv  bool
	refusePty  bool
	wg         sync.WaitGroup
}

func newHostKey(t *testing.T) xssh.Signer {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := xssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

// newServer starts a server. Fake sudo, sshd and poweroff programs are on the
// PATH of its login shells, and its profile prints noise, which vgo must keep
// out of the output.
func newServer(t *testing.T) *testServer {
	t.Helper()
	s := &testServer{t: t, sh: posixShell(t), home: t.TempDir(), hostKey: newHostKey(t)}
	bin := filepath.Join(s.home, "bin")
	s.mkdir(bin)
	s.mkdir(filepath.Join(s.home, ".ssh"))
	s.write(filepath.Join(bin, "sudo"), "#!/bin/sh\n"+
		"while [ \"$1\" = -E ] || [ \"$1\" = -H ]; do shift; done\n"+
		"export VGO_SUDO=1\nexec \"$@\"\n")
	s.write(filepath.Join(bin, "sshd"), "#!/bin/sh\ncat ~/sshd-T 2>/dev/null\n")
	for _, name := range []string{"poweroff", "systemctl", "shutdown"} {
		s.write(filepath.Join(bin, name), "#!/bin/sh\necho "+name+" \"$@\" sudo=$VGO_SUDO > ~/halted\n")
	}
	s.write(filepath.Join(s.home, ".profile"), "echo profile noise\necho profile noise >&2\n"+
		"b="+shellQuote(filepath.ToSlash(bin))+"\n"+
		"if command -v cygpath >/dev/null 2>&1; then b=$(cygpath -u \"$b\"); fi\n"+
		"PATH=\"$b:$PATH\"\n")

	var err error
	s.listener, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.wg.Go(s.serve)
	t.Cleanup(s.stop)
	return s
}

func (s *testServer) mkdir(path string) {
	s.t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		s.t.Fatal(err)
	}
}

func (s *testServer) write(path, content string) {
	s.t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		s.t.Fatal(err)
	}
}

func (s *testServer) read(path string) string {
	s.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.t.Fatal(err)
	}
	return string(data)
}

func (s *testServer) authorizedKeys() string { return filepath.Join(s.home, ".ssh", "authorized_keys") }

// authorize lets the keys log in.
func (s *testServer) authorize(lines ...string) {
	s.write(s.authorizedKeys(), strings.Join(lines, "\n")+"\n")
}

func (s *testServer) port() int { return s.listener.Addr().(*net.TCPAddr).Port }

func (s *testServer) stop() {
	_ = s.listener.Close()
	s.dropAll()
	s.wg.Wait()
}

// dropAll closes every connection without a goodbye.
func (s *testServer) dropAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns {
		_ = c.Close()
	}
	s.conns = nil
}

// seen returns copies of what the server recorded.
func (s *testServer) seen(list *[]string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(*list)
}

func (s *testServer) count(n *int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return *n
}

func (s *testServer) record(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

// chosen reads one of the choices.
func (s *testServer) chosen(choice *bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return *choice
}

func (s *testServer) serve() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.record(func() { s.conns = append(s.conns, conn) })
		s.wg.Go(func() { s.handle(conn) })
	}
}

func (s *testServer) config() *xssh.ServerConfig {
	config := &xssh.ServerConfig{
		PublicKeyCallback: func(_ xssh.ConnMetadata, key xssh.PublicKey) (*xssh.Permissions, error) {
			line := strings.TrimSpace(string(xssh.MarshalAuthorizedKey(key)))
			s.record(func() { s.offered = append(s.offered, line) })
			file := s.authorizedKeys()
			s.record(func() {
				if s.keysFile != "" {
					file = s.keysFile
				}
			})
			rest := []byte(s.read(file))
			for len(rest) > 0 {
				known, _, _, remaining, err := xssh.ParseAuthorizedKey(rest)
				if err != nil {
					break
				}
				if bytes.Equal(known.Marshal(), key.Marshal()) {
					return &xssh.Permissions{Extensions: map[string]string{"method": "publickey " + line}}, nil
				}
				rest = remaining
			}
			return nil, errors.New("unknown key")
		},
		PasswordCallback: func(_ xssh.ConnMetadata, password []byte) (*xssh.Permissions, error) {
			if s.password == "" || string(password) != s.password {
				return nil, errors.New("wrong password")
			}
			return &xssh.Permissions{Extensions: map[string]string{"method": "password"}}, nil
		},
	}
	s.record(func() { config.AddHostKey(s.hostKey) })
	return config
}

func (s *testServer) handle(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	server, channels, requests, err := xssh.NewServerConn(conn, s.config())
	if err != nil {
		return
	}
	s.record(func() {
		s.users = append(s.users, server.User())
		s.methods = append(s.methods, server.Permissions.Extensions["method"])
	})
	s.wg.Go(func() {
		for r := range requests {
			if r.Type == "keepalive@openssh.com" {
				s.record(func() { s.pings++ })
			}
			if r.WantReply {
				_ = r.Reply(false, nil)
			}
		}
	})
	for newChannel := range channels {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(xssh.UnknownChannelType, "")
			continue
		}
		channel, requests, err := newChannel.Accept()
		if err != nil {
			return
		}
		s.wg.Go(func() { s.session(conn, server, channel, requests) })
	}
}

func (s *testServer) session(conn net.Conn, server *xssh.ServerConn, channel xssh.Channel, requests <-chan *xssh.Request) {
	var (
		env []string
		pty bool
	)
	// Ends what the channel started once the client closes it.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reply := func(r *xssh.Request, ok bool) {
		if r.WantReply {
			_ = r.Reply(ok, nil)
		}
	}
	for r := range requests {
		switch r.Type {
		case "env":
			var e envRequest
			if xssh.Unmarshal(r.Payload, &e) != nil || s.chosen(&s.refuseEnv) {
				reply(r, false)
				continue
			}
			env = append(env, e.Name+"="+e.Value)
			s.record(func() { s.envs = append(s.envs, e.Name+"="+e.Value) })
			reply(r, true)
		case "pty-req":
			if s.chosen(&s.refusePty) {
				reply(r, false)
				continue
			}
			pty = true
			s.record(func() { s.ptys++ })
			reply(r, true)
		case "auth-agent-req@openssh.com":
			s.record(func() { s.agentAsks++ })
			if agentChannel, agentRequests, err := server.OpenChannel("auth-agent@openssh.com", nil); err == nil {
				go xssh.DiscardRequests(agentRequests)
				env = append(env, "SSH_AUTH_SOCK=/forwarded/agent")
				_ = agentChannel.Close()
			}
			reply(r, true)
		case "exec":
			var e execRequest
			if xssh.Unmarshal(r.Payload, &e) != nil {
				reply(r, false)
				continue
			}
			s.record(func() { s.execs = append(s.execs, e.Command) })
			reply(r, true)
			s.wg.Go(func() { s.run(ctx, conn, channel, e.Command, env, pty) })
		default:
			reply(r, false)
		}
	}
}

// shellCommands are commands whose standard input is a script.
func isShell(command string) bool {
	return strings.HasSuffix(command, "bash -l") || strings.HasSuffix(command, "sh")
}

func (s *testServer) run(ctx context.Context, conn net.Conn, channel xssh.Channel, command string, env []string, pty bool) {
	defer func() { _ = channel.Close() }()

	var input io.Reader = channel
	if isShell(command) {
		script, err := io.ReadAll(channel)
		if err != nil {
			return
		}
		s.record(func() { s.scripts = append(s.scripts, string(script)) })
		if s.drop != nil && s.drop(string(script)) {
			_ = conn.Close()
			return
		}
		if pty {
			// A terminal echoes what it is sent, until stty takes effect.
			if _, err := channel.Write(script); err != nil {
				return
			}
		}
		input = bytes.NewReader(script)
	}

	cmd := exec.CommandContext(ctx, s.sh, "-c", command)
	cmd.Dir = s.home
	cmd.Env = append(os.Environ(), "HOME="+s.home, "MSYS2_PATH_TYPE=inherit", "VGO_SUDO=", "SSH_AUTH_SOCK=",
		"PATH="+filepath.Join(s.home, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdout = channel
	cmd.Stderr = channel.Stderr()
	if pty {
		cmd.Stderr = channel
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		s.t.Error(err)
		return
	}
	if err := cmd.Start(); err != nil {
		if ctx.Err() == nil { // else the client gave up on the channel
			s.t.Error(err)
		}
		return
	}
	go func() {
		_, _ = io.Copy(stdin, input)
		_ = stdin.Close()
	}()
	status := 0
	if err := cmd.Wait(); err != nil {
		var exitError *exec.ExitError
		if !errors.As(err, &exitError) {
			return
		}
		status = exitError.ExitCode()
	}
	var (
		noStatus, linger bool
		killSignal       string
	)
	s.record(func() { noStatus, linger, killSignal = s.noStatus, s.linger, s.killSignal })
	switch {
	case noStatus:
	case killSignal != "":
		_, _ = channel.SendRequest("exit-signal", false, xssh.Marshal(exitSignalRequest{Signal: killSignal}))
	default:
		_, _ = channel.SendRequest("exit-status", false, xssh.Marshal(exitStatusRequest{Status: uint32(status)}))
	}
	if linger {
		<-ctx.Done() // until the client closes the channel
	}
}

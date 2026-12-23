package ssh

import (
	"context"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	xssh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
)

func TestUnsupportedSettings(t *testing.T) {
	for name, change := range map[string]func(*config.SSH){
		"config":          func(cfg *config.SSH) { cfg.Config.V = "ssh.cfg" },
		"default config":  func(cfg *config.SSH) { cfg.Default.Config.V = "ssh.cfg" },
		"verify_host_key": func(cfg *config.SSH) { cfg.VerifyHostKey.V = "always" },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Connect(newMachine(t, change), nil)
			if !errors.Is(err, ErrUnsupportedSetting) {
				t.Errorf("Connect: %v", err)
			}
		})
	}
	m := newMachine(t, func(cfg *config.SSH) { cfg.ProxyCommand.V = "nc %h %p | tee log" })
	if err := checkSettings(&m.cfg.SSH, "windows"); !errors.Is(err, ErrUnsupportedSetting) {
		t.Errorf("a pipe on Windows: %v", err)
	}
	if err := checkSettings(&m.cfg.SSH, "linux"); err != nil {
		t.Errorf("a pipe elsewhere: %v", err)
	}
	if c, err := Connect(newMachine(t, nil), nil); err != nil || c == nil {
		t.Errorf("the defaults: %v", err)
	}
}

func TestReadyAndWaitReady(t *testing.T) {
	s := newServer(t)
	path, public := keyFile(t, "rsa")
	s.authorize(public)
	m := newMachine(t, nil)

	var ready atomic.Bool
	var asked atomic.Int32
	details := infoFor(s, path)
	c := connectTestCommunicator(t, m, func(ctx context.Context) (*core.SSHInfo, error) {
		if asked.Add(1) > 3 {
			ready.Store(true)
		}
		if !ready.Load() {
			return nil, nil
		}
		return details(ctx)
	})

	if ok, err := c.Ready(limited(t)); ok || err != nil {
		t.Fatalf("Ready before the machine is: %v %v", ok, err)
	}
	if _, err := c.Execute(limited(t), core.GuestCommand{}); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Execute before the machine is: %v", err)
	}
	if err := c.WaitReady(limited(t)); err != nil {
		t.Fatal(err)
	}
	if ok, err := c.Ready(limited(t)); !ok || err != nil {
		t.Errorf("Ready: %v %v", ok, err)
	}
	for _, want := range []string{
		"SSH address: 127.0.0.1:" + strconv.Itoa(s.port()),
		"SSH username: vagrant",
		"SSH auth method: private key",
	} {
		if !strings.Contains(m.ui.text(), want) {
			t.Errorf("no %q in %q", want, m.ui.text())
		}
	}
}

// closedPort is a port nothing listens on.
func closedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

// infoAt names a port and no keys.
func infoAt(port int) Info {
	return func(context.Context) (*core.SSHInfo, error) {
		return &core.SSHInfo{Host: "127.0.0.1", Port: port}, nil
	}
}

func TestWaitReadyUntilTheMachineAnswers(t *testing.T) {
	s := newServer(t)
	path, public := keyFile(t, "ed25519")
	s.authorize(public)
	m := newMachine(t, nil)
	nobody := closedPort(t)

	var asked atomic.Int32
	c := connectTestCommunicator(t, m, func(context.Context) (*core.SSHInfo, error) {
		port := s.port()
		if asked.Add(1) < 3 {
			port = nobody
		}
		return &core.SSHInfo{Host: "127.0.0.1", Port: port, PrivateKeyPaths: []string{path}}, nil
	})
	if err := c.WaitReady(limited(t)); err != nil {
		t.Fatal(err)
	}
	// The same warning is not repeated at once.
	if got := strings.Count(m.ui.text(), "Retrying..."); got != 1 {
		t.Errorf("%d warnings: %s", got, m.ui.text())
	}
}

func TestConnectionRefused(t *testing.T) {
	m := newMachine(t, func(cfg *config.SSH) { cfg.ConnectRetries.V = 3; cfg.Password.V = "p" })
	var asked int
	port := closedPort(t)
	c := connectTestCommunicator(t, m, func(ctx context.Context) (*core.SSHInfo, error) {
		asked++
		return infoAt(port)(ctx)
	})
	c.cfg.ConnectRetryDelay.V = 0.2

	if ok, err := c.Ready(limited(t)); ok || err != nil {
		t.Errorf("Ready: %v %v", ok, err)
	}
	start := time.Now()
	_, err := c.Execute(limited(t), core.GuestCommand{Line: "true"})
	if !errors.Is(err, ErrConnect) {
		t.Fatalf("Execute: %v", err)
	}
	// Three attempts, so two pauses of connect_retry_delay.
	if elapsed := time.Since(start); elapsed < 400*time.Millisecond {
		t.Errorf("gave up after %s", elapsed)
	}
	if asked != 2 {
		t.Errorf("asked for the details %d times", asked)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	err = c.WaitReady(ctx)
	if !errors.Is(err, ErrNotReady) || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrConnect) {
		t.Errorf("WaitReady with no time left: %v", err)
	}
	ctx, cancel = context.WithCancel(t.Context())
	cancel()
	if err := c.WaitReady(ctx); !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("WaitReady cancelled: %v", err)
	}
}

type waitStep struct{ run func(context.Context) error }

func (w waitStep) Call(ctx context.Context, _ *action.Run, next action.Next) error {
	if err := w.run(ctx); err != nil {
		return err
	}
	return next(ctx)
}

func TestWaitReadyInterrupted(t *testing.T) {
	// A server that accepts and says nothing: only the interrupt ends the wait.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	held := make(chan net.Conn, 16)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				close(held)
				return
			}
			held <- conn
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		for conn := range held {
			_ = conn.Close()
		}
	})

	m := newMachine(t, func(cfg *config.SSH) { cfg.ConnectTimeout.V = 60; cfg.Password.V = "p" })
	c := connectTestCommunicator(t, m, infoAt(l.Addr().(*net.TCPAddr).Port))
	interrupt := make(chan struct{})
	time.AfterFunc(300*time.Millisecond, func() { close(interrupt) })

	start := time.Now()
	runner := action.Runner{Interrupt: interrupt}
	err = runner.Run(limited(t), &action.Run{}, action.Chain{{ID: "wait", New: func() action.Middleware { return waitStep{c.WaitReady} }}})
	if !errors.Is(err, action.ErrInterrupted) || time.Since(start) > 10*time.Second {
		t.Errorf("%v after %s", err, time.Since(start))
	}
}

func TestConnectTimeout(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	m := newMachine(t, func(cfg *config.SSH) { cfg.ConnectTimeout.V = 1; cfg.Password.V = "p" })
	c := connectTestCommunicator(t, m, infoAt(l.Addr().(*net.TCPAddr).Port))
	start := time.Now()
	_, err = c.Execute(limited(t), core.GuestCommand{})
	elapsed := time.Since(start)
	if !errors.Is(err, ErrConnect) || !strings.Contains(err.Error(), "Connection timeout.") {
		t.Errorf("%v", err)
	}
	if elapsed < 900*time.Millisecond || elapsed > 20*time.Second {
		t.Errorf("gave up after %s", elapsed)
	}
}

// A system that is booting may refuse a key it has not installed yet.
func TestWaitReadyWaitsOutARefusedKey(t *testing.T) {
	s := newServer(t)
	path, public := keyFile(t, "ed25519")
	m := newMachine(t, func(cfg *config.SSH) { cfg.ConnectRetryDelay.V = 0.05 })
	c := connectTestCommunicator(t, m, infoFor(s, path))

	short, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err := c.WaitReady(short)
	if !errors.Is(err, ErrNotReady) || !errors.Is(err, ErrAuthentication) {
		t.Fatalf("while refused: %v", err)
	}
	if !strings.Contains(m.ui.text(), "Authentication failure. Retrying") {
		t.Errorf("nothing was said about it: %q", m.ui.text())
	}

	installed := make(chan struct{})
	go func() {
		defer close(installed)
		time.Sleep(200 * time.Millisecond)
		s.authorize(public)
	}()
	if err := c.WaitReady(limited(t)); err != nil {
		t.Errorf("after the key was installed: %v", err)
	}
	<-installed
}

// lateContext has a time limit that has passed a moment before it says so,
// which is how the dialer can see a real one.
type lateContext struct {
	context.Context
	passed atomic.Bool
	done   chan struct{}
}

func (c *lateContext) Deadline() (time.Time, bool) {
	if c.passed.Load() {
		return time.Now().Add(-time.Millisecond), true
	}
	return time.Now().Add(time.Minute), true
}

func (c *lateContext) Done() <-chan struct{} { return c.done }

func (c *lateContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// The attempt the time limit cuts off says nothing about the machine: the
// reason of the one before it is what the user needs.
func TestWaitReadyKeepsTheReasonAtTheTimeLimit(t *testing.T) {
	s := newServer(t)
	path, _ := keyFile(t, "ed25519")
	m := newMachine(t, func(cfg *config.SSH) { cfg.ConnectRetryDelay.V = 0.01 })

	limit := &lateContext{Context: t.Context(), done: make(chan struct{})}
	var asked atomic.Int32
	info := infoFor(s, path)
	c := connectTestCommunicator(t, m, func(ctx context.Context) (*core.SSHInfo, error) {
		if asked.Add(1) == 2 {
			limit.passed.Store(true)
			time.AfterFunc(200*time.Millisecond, func() { close(limit.done) })
		}
		return info(ctx)
	})

	err := c.WaitReady(limit)
	if !errors.Is(err, ErrNotReady) || !errors.Is(err, ErrAuthentication) {
		t.Errorf("WaitReady: %v", err)
	}
}

func TestAuthenticationRefused(t *testing.T) {
	s := newServer(t)
	path, _ := keyFile(t, "ed25519")
	m := newMachine(t, func(cfg *config.SSH) { cfg.ConnectRetries.V = 10; cfg.ConnectRetryDelay.V = 30 })
	c := connectTestCommunicator(t, m, infoFor(s, path))
	start := time.Now()
	// Not ready, but waiting may still help, so this is no error.
	if ok, err := c.Ready(limited(t)); ok || err != nil {
		t.Errorf("Ready: %v %v", ok, err)
	}
	if _, err := c.Execute(limited(t), core.GuestCommand{}); !errors.Is(err, ErrAuthentication) {
		t.Errorf("Execute: %v", err)
	}
	if time.Since(start) > 20*time.Second {
		t.Error("waited although waiting cannot help")
	}
}

func TestPassword(t *testing.T) {
	s := newServer(t)
	s.password = "s3cret"
	m := newMachine(t, func(cfg *config.SSH) { cfg.Password.V = "s3cret" })
	c := connectTestCommunicator(t, m, infoFor(s))
	if err := c.WaitReady(limited(t)); err != nil {
		t.Fatal(err)
	}
	if got := s.seen(&s.methods); !slices.Equal(got, []string{"password"}) {
		t.Errorf("methods %q", got)
	}
	if !strings.Contains(m.ui.text(), "SSH auth method: password") {
		t.Errorf("ui %q", m.ui.text())
	}
}

func TestKeyFiles(t *testing.T) {
	s := newServer(t)
	good, public := keyFile(t, "ecdsa256")
	other, _ := keyFile(t, "ed25519")
	s.authorize(public)

	// The second key is the one the server knows.
	c := connectTestCommunicator(t, newMachine(t, nil), infoFor(s, other, good))
	if err := c.WaitReady(limited(t)); err != nil {
		t.Fatal(err)
	}

	pair, err := xssh.MarshalPrivateKeyWithPassphrase(newRawKey(t), "", []byte("phrase"))
	if err != nil {
		t.Fatal(err)
	}
	encrypted := filepath.Join(t.TempDir(), "encrypted")
	if err := os.WriteFile(encrypted, pem.EncodeToMemory(pair), 0o600); err != nil {
		t.Fatal(err)
	}
	garbage := filepath.Join(t.TempDir(), "garbage")
	if err := os.WriteFile(garbage, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		encrypted:                             "passphrase",
		garbage:                               "parse",
		filepath.Join(t.TempDir(), "missing"): "missing",
	} {
		c := connectTestCommunicator(t, newMachine(t, nil), infoFor(s, path))
		err := c.WaitReady(limited(t))
		if !errors.Is(err, ErrKeyFile) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", path, err)
		}
	}
}

// agentServer is an SSH agent on a unix socket that holds one new key.
func agentServer(t *testing.T) (socket, public string) {
	t.Helper()
	ring := agent.NewKeyring()
	private := newRawKey(t)
	if err := ring.Add(agent.AddedKey{PrivateKey: private}); err != nil {
		t.Fatal(err)
	}
	keys, err := ring.List()
	if err != nil {
		t.Fatal(err)
	}
	public = keys[0].String()

	dir, err := os.MkdirTemp("", "agent")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket = filepath.Join(dir, "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Skipf("no unix sockets: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				if err := agent.ServeAgent(ring, conn); err != nil && !errors.Is(err, io.EOF) {
					t.Log(err)
				}
			}()
		}
	}()
	return socket, public
}

func TestKeysOnlyAndAgent(t *testing.T) {
	socket, public := agentServer(t)
	for _, keysOnly := range []bool{false, true} {
		s := newServer(t)
		s.authorize(public)
		m := newMachine(t, func(cfg *config.SSH) { cfg.KeysOnly.V = keysOnly; cfg.ForwardAgent.V = true })
		c := connectTestCommunicator(t, m, infoFor(s))
		c.lookupEnv = func(key string) (string, bool) { return socket, key == "SSH_AUTH_SOCK" }
		c.goos = "linux"
		if keysOnly {
			if _, err := c.Execute(limited(t), core.GuestCommand{}); !errors.Is(err, ErrAuthentication) {
				t.Errorf("keys_only with a key only in the agent: %v", err)
			}
			continue
		}
		err := c.WaitReady(limited(t))
		if err != nil {
			t.Fatal(err)
		}
		if s.count(&s.agentAsks) == 0 {
			t.Error("forward_agent did not ask the server")
		}
		// The superuser is told where the forwarded agent is.
		_, out, _ := run(t, c, core.GuestCommand{Line: `echo "$SSH_AUTH_SOCK"`, Sudo: true})
		if out != "/forwarded/agent\n" {
			t.Errorf("SSH_AUTH_SOCK %q", out)
		}
		scripts := s.seen(&s.scripts)
		if last := scripts[len(scripts)-1]; !strings.Contains(last, `export SSH_AUTH_SOCK="/forwarded/agent"`) {
			t.Errorf("script %q", last)
		}
	}
}

func TestForwardAgentWithoutAgent(t *testing.T) {
	_, m, c := connected(t, func(cfg *config.SSH) { cfg.ForwardAgent.V = true })
	c.goos = "linux"
	if err := c.WaitReady(limited(t)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.ui.text(), "no SSH agent is running") {
		t.Errorf("ui %q", m.ui.text())
	}
}

func TestVerifyHostKey(t *testing.T) {
	for mode, changedKeyAccepted := range map[string]bool{
		"never":                       true,
		"accepts_new_or_local_tunnel": true, // the tests are on the loopback
		"accept_new":                  false,
	} {
		t.Run(mode, func(t *testing.T) {
			s, _, c := connected(t, func(cfg *config.SSH) { cfg.VerifyHostKey.V = mode })
			run(t, c, core.GuestCommand{})
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			run(t, c, core.GuestCommand{}) // the same key again
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			key := newHostKey(t)
			s.record(func() { s.hostKey = key })
			_, err := c.Execute(limited(t), core.GuestCommand{})
			switch {
			case changedKeyAccepted && err != nil:
				t.Error(err)
			case !changedKeyAccepted && !errors.Is(err, ErrHostKey):
				t.Errorf("a changed host key: %v", err)
			}
		})
	}
}

func TestDisableDeprecatedAlgorithms(t *testing.T) {
	m := newMachine(t, nil)
	c := connectTestCommunicator(t, m, nil)
	rsaPath, _ := keyFile(t, "rsa")
	signer, err := c.loadKey(rsaPath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(signer.Algorithms(), xssh.KeyAlgoRSA) {
		t.Errorf("by default: %q", signer.Algorithms())
	}
	c.cfg.DisableDeprecatedAlgorithms.V = true
	signer, err = c.loadKey(rsaPath)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(signer.Algorithms(), xssh.KeyAlgoRSA) {
		t.Errorf("when disabled: %q", signer.Algorithms())
	}
	if _, err := signer.SignWithAlgorithm(nil, nil, xssh.KeyAlgoRSA); err == nil {
		t.Error("signed with a disabled algorithm")
	}
}

// relay is a runner whose "program" joins its standard streams to a TCP
// address, as "nc host port" does.
type relay struct {
	process.Runner

	commands chan process.Command
	target   string
}

func (r relay) Run(ctx context.Context, cmd process.Command) (process.Result, error) {
	r.commands <- cmd
	conn, err := net.Dial("tcp", r.target)
	if err != nil {
		return process.Result{ExitCode: 1}, nil
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	go func() { _, _ = io.Copy(conn, cmd.Stdin) }()
	_, _ = io.Copy(cmd.Stdout, conn)
	return process.Result{}, nil
}

func TestProxyCommand(t *testing.T) {
	s := newServer(t)
	path, public := keyFile(t, "ed25519")
	s.authorize(public)
	m := newMachine(t, func(cfg *config.SSH) {
		cfg.ProxyCommand.V = "nc -u %r@%h %p 100%%"
		cfg.RemoteUser.V = "jump"
	})
	// The address cannot be dialled: only the proxy reaches the server.
	c := connectTestCommunicator(t, m, func(context.Context) (*core.SSHInfo, error) {
		return &core.SSHInfo{Host: "guest.invalid", Port: 2200, PrivateKeyPaths: []string{path}}, nil
	})
	commands := make(chan process.Command, 4)
	c.runner = relay{commands: commands, target: net.JoinHostPort("127.0.0.1", strconv.Itoa(s.port()))}
	c.goos = "linux"

	_, out, _ := run(t, c, core.GuestCommand{Line: "echo through"})
	if out != "through\n" {
		t.Errorf("out %q", out)
	}
	cmd := <-commands
	if cmd.Path != "/bin/sh" || !slices.Equal(cmd.Args, []string{"-c", "nc -u jump@guest.invalid 2200 100%"}) || !cmd.Shield {
		t.Errorf("ran %s %q", cmd.Path, cmd.Args)
	}
}

func TestProxyCommandFailsAndIsRefused(t *testing.T) {
	m := newMachine(t, func(cfg *config.SSH) { cfg.ProxyCommand.V = "nc %h %p"; cfg.Password.V = "p" })
	c := connectTestCommunicator(t, m, infoAt(1))
	c.runner = relay{commands: make(chan process.Command, 4), target: "127.0.0.1:" + strconv.Itoa(closedPort(t))}
	c.goos = "linux"
	if _, err := c.Execute(limited(t), core.GuestCommand{}); !errors.Is(err, ErrConnect) {
		t.Errorf("a proxy that ends: %v", err)
	}

	// A host that would be read by the shell is not put into the command.
	c = connectTestCommunicator(t, m, func(context.Context) (*core.SSHInfo, error) {
		return &core.SSHInfo{Host: "a;touch x", Port: 22}, nil
	})
	c.goos = "linux"
	if _, err := c.Execute(limited(t), core.GuestCommand{}); !errors.Is(err, ErrUnsupportedSetting) {
		t.Errorf("an unsafe host: %v", err)
	}
}

// TestProxyProgram runs a real program as the proxy.
func TestProxyProgram(t *testing.T) {
	m := newMachine(t, func(cfg *config.SSH) { cfg.ProxyCommand.V = "vgo-no-such-program %h"; cfg.Password.V = "p" })
	c := connectTestCommunicator(t, m, infoAt(22))
	start := time.Now()
	if _, err := c.Execute(limited(t), core.GuestCommand{}); !errors.Is(err, ErrConnect) {
		t.Errorf("%v", err)
	}
	if time.Since(start) > 30*time.Second {
		t.Error("a missing program was waited for")
	}
}

func TestSplitWindows(t *testing.T) {
	got, err := splitWindows(`"C:\Program Files\c.exe" -S "a b|c" host  22`)
	want := []string{`C:\Program Files\c.exe`, "-S", "a b|c", "host", "22"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, %v", got, err)
	}
	for _, bad := range []string{"", "  ", `a "b`, "a | b", "a > b"} {
		if _, err := splitWindows(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// A frozen machine behind VirtualBox's NAT: the port takes the connection and
// the system never answers. WaitReady gives up at the time limit, however
// often it has to try.
func TestWaitReadyStopsAtTheLimitWhenNothingAnswers(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	m := newMachine(t, func(cfg *config.SSH) { cfg.ConnectTimeout.V = 1; cfg.Password.V = "p" })
	c := connectTestCommunicator(t, m, infoAt(l.Addr().(*net.TCPAddr).Port))
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	start := time.Now()
	err = c.WaitReady(ctx)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrNotReady) {
		t.Errorf("WaitReady: %v", err)
	}
	if elapsed > 7*time.Second {
		t.Errorf("WaitReady gave up after %s, the limit was 4s", elapsed)
	}
}

// A machine that froze right after the login: the connection stands and nothing
// is answered any more. Without keepalive only the time limit ends the wait.
func TestWaitReadyStopsAtTheLimitWhenTheMachineFreezesAfterTheLogin(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	server := &xssh.ServerConfig{NoClientAuth: true}
	server.AddHostKey(newHostKey(t))
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
			// The channels and requests of the client are never looked at.
			go func() { _, _, _, _ = xssh.NewServerConn(conn, server) }()
		}
	}()
	m := newMachine(t, func(cfg *config.SSH) { cfg.KeepAlive.V = false; cfg.Password.V = "p" })
	c := connectTestCommunicator(t, m, infoAt(l.Addr().(*net.TCPAddr).Port))
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- c.WaitReady(ctx) }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrNotReady) {
			t.Errorf("WaitReady: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("WaitReady still waits, long after its limit")
	}
}

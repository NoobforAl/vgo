package ssh

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	xssh "golang.org/x/crypto/ssh"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/keys"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
)

type recordedUI struct {
	ui.UI // unused methods

	mu    sync.Mutex
	lines []string
}

func (u *recordedUI) add(kind, msg string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.lines = append(u.lines, kind+": "+msg)
}

func (u *recordedUI) Detail(msg string) { u.add("detail", msg) }
func (u *recordedUI) Warn(msg string)   { u.add("warn", msg) }

func (u *recordedUI) text() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return strings.Join(u.lines, "\n")
}

type testMachine struct {
	core.MachineContext // unused methods

	cfg  *config.Config
	ui   *recordedUI
	data *state.Machine
}

func (m *testMachine) Config() *config.Config { return m.cfg }
func (m *testMachine) UI() ui.UI              { return m.ui }
func (m *testMachine) Data() *state.Machine   { return m.data }

// newMachine is a machine with the default configuration, changed by change.
func newMachine(t *testing.T, change func(*config.SSH)) *testMachine {
	t.Helper()
	env, err := config.Resolve(nil, config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := env.Machines[0].Config
	cfg.SSH.ConnectRetries.V = 1
	cfg.SSH.ConnectRetryDelay.V = 0.01
	cfg.SSH.ConnectTimeout.V = 5
	if change != nil {
		change(&cfg.SSH)
	}
	project, err := state.NewProject(platform.Host(), keyDir(t))
	if err != nil {
		t.Fatal(err)
	}
	data, err := project.Machine("default", "virtualbox")
	if err != nil {
		t.Fatal(err)
	}
	return &testMachine{cfg: cfg, ui: &recordedUI{}, data: data}
}

// keyFile writes a new key and returns its path and authorized_keys line.
func keyFile(t *testing.T, keyType string) (path, public string) {
	t.Helper()
	pair, err := keys.Generate(keyType)
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(keyDir(t), "key")
	if err := keys.Write(path, pair.Private); err != nil {
		t.Fatal(err)
	}
	return path, pair.Public
}

// infoFor gives the SSH details of a server, with the keys.
func infoFor(s *testServer, paths ...string) Info {
	return func(context.Context) (*core.SSHInfo, error) {
		return &core.SSHInfo{Host: "127.0.0.1", Port: s.port(), Username: "vagrant", PrivateKeyPaths: paths}, nil
	}
}

func connectTestCommunicator(t *testing.T, m *testMachine, info Info) *Communicator {
	t.Helper()
	c, err := newCommunicator(m, info)
	if err != nil {
		t.Fatal(err)
	}
	c.poll = 10 * time.Millisecond
	c.exitGrace = 200 * time.Millisecond
	c.lookupEnv = func(string) (string, bool) { return "", false }
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	return c
}

// connected returns a server, a machine and a communicator that logs in with a
// key the server knows.
func connected(t *testing.T, change func(*config.SSH)) (*testServer, *testMachine, *Communicator) {
	t.Helper()
	s := newServer(t)
	path, public := keyFile(t, "ed25519")
	s.authorize(public)
	m := newMachine(t, change)
	return s, m, connectTestCommunicator(t, m, infoFor(s, path))
}

// context with a limit, so that a hanging test fails rather than blocks.
func limited(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func publicOf(t *testing.T, path string) string {
	t.Helper()
	signer, err := xssh.ParsePrivateKey([]byte(readFile(t, path)))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(xssh.MarshalAuthorizedKey(signer.PublicKey())))
}

// keyDir is t.TempDir for key files: on Windows a virus scanner may hold a new
// file for a moment, and t.TempDir does not wait for it when removing.
func keyDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "vgo-keys")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(10 * time.Second)
		for err := os.RemoveAll(dir); err != nil; err = os.RemoveAll(dir) {
			if time.Now().After(deadline) {
				t.Error(err)
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	return dir
}

package ssh

// What the tests of the other package use.

import (
	"context"
	"testing"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/keys"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/state"
)

type (
	TestServer  = testServer
	TestMachine = testMachine
)

func NewTestServer(t *testing.T) *TestServer { return newServer(t) }

func NewTestMachine(t *testing.T, change func(*config.SSH)) *TestMachine {
	return newMachine(t, change)
}

func NewTestCommunicator(t *testing.T, m core.MachineContext, info func(context.Context) (*core.SSHInfo, error)) core.Communicator {
	t.Helper()
	return connectTestCommunicator(t, m.(*testMachine), info)
}

func PublicOf(t *testing.T, path string) string { return publicOf(t, path) }

func KeyFile(t *testing.T) (path, public string) { return keyFile(t, "ed25519") }

// InsecureFiles writes Vagrant's insecure keys to a new home.
func InsecureFiles(t *testing.T) (paths, public []string) {
	t.Helper()
	p := platform.Host()
	dir := keyDir(t)
	p.LookupEnv = func(key string) (string, bool) { return dir, key == "VGO_HOME" }
	home, err := state.NewHome(p)
	if err != nil {
		t.Fatal(err)
	}
	if paths, err = keys.Insecure(home); err != nil {
		t.Fatal(err)
	}
	if public, err = keys.InsecurePublicKeys(); err != nil {
		t.Fatal(err)
	}
	return paths, public
}

func (m *testMachine) Messages() string { return m.ui.text() }

func (s *testServer) Port() int                       { return s.port() }
func (s *testServer) Authorize(lines ...string)       { s.authorize(lines...) }
func (s *testServer) AuthorizedKeys() string          { return s.read(s.authorizedKeys()) }
func (s *testServer) WriteAuthorizedKeys(text string) { s.write(s.authorizedKeys(), text) }
func (s *testServer) SetSSHD(output string)           { s.write(s.home+"/sshd-T", output) }
func (s *testServer) Halted() string                  { return s.read(s.home + "/halted") }

func (s *testServer) LastLogin() string {
	methods := s.seen(&s.methods)
	if len(methods) == 0 {
		return ""
	}
	return methods[len(methods)-1]
}

// IgnoreNewKeys makes the server accept only the keys it trusts now, whatever
// is written later.
func (s *testServer) IgnoreNewKeys() {
	trusted := s.AuthorizedKeys()
	path := s.home + "/trusted"
	s.write(path, trusted)
	s.record(func() { s.keysFile = path })
}

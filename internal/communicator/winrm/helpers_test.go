// SPDX-License-Identifier: MIT

package winrm

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/rubyfile"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
	"github.com/NoobforAl/vgo/test/fakes/winrmfake"
)

const password = "s3cret pass'word"

// machine is what the communicator asks of a machine.
type machine struct {
	cfg *config.Config
	ui  *uitest.Recorder
}

func (m *machine) Name() string           { return "win" }
func (m *machine) ProviderName() string   { return "virtualbox" }
func (m *machine) ID() string             { return "id" }
func (m *machine) Config() *config.Config { return m.cfg }
func (m *machine) UI() ui.UI              { return m.ui }
func (m *machine) Data() *state.Machine   { return nil }
func (m *machine) ProjectDir() string     { return "." }

// configured returns a Windows machine with the lines added to its Vagrantfile.
func configured(t *testing.T, lines ...string) *machine {
	t.Helper()
	text := "Vagrant.configure(\"2\") do |config|\n config.vm.box = \"w\"\n config.vm.communicator = \"winrm\"\n " +
		strings.Join(lines, "\n ") + "\nend\n"
	file, err := rubyfile.Parse("Vagrantfile", []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	env, err := config.Resolve([]config.Layer{{Name: config.LayerProject, File: file}}, config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return &machine{cfg: env.Machines[0].Config, ui: &uitest.Recorder{}}
}

// forwarder says which port of this computer reaches the machine.
type forwarder struct {
	mu      sync.Mutex
	port    int
	stopped int // the number of questions still answered with "does not run"
}

func (f *forwarder) LoopbackPort(context.Context, int) (int, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped > 0 {
		f.stopped--
		return 0, false, nil
	}
	return f.port, true, nil
}

// fake starts an endpoint and returns a communicator of a machine behind it,
// with the transport "plaintext", which the fake takes.
func fake(t *testing.T, o winrmfake.Options, lines ...string) (*winrmfake.Server, *Communicator, *machine) {
	t.Helper()
	o.User, o.Password = "vagrant", password
	server := winrmfake.Start(t, o)
	transport := ":plaintext"
	if o.TLS {
		transport = ":ssl"
	}
	m := configured(t, append([]string{
		"config.winrm.transport = " + transport,
		`config.winrm.password = "` + password + `"`,
	}, lines...)...)
	c := newCommunicator(m, &forwarder{port: server.Port})
	c.retryDelay, c.poll, c.grace = 10*time.Millisecond, 5*time.Millisecond, 5*time.Second
	return server, c, m
}

// limited is a context that no test should outlast.
func limited(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

// run runs a command and fails the test if it could not be run.
func run(t *testing.T, c *Communicator, command core.GuestCommand) (status int, stdout, stderr string) {
	t.Helper()
	var out, problem bytes.Buffer
	command.Stdout, command.Stderr = &out, &problem
	status, err := c.Execute(limited(t), command)
	if err != nil {
		t.Fatalf("execute %q: %v\n%s", command.Line, err, &problem)
	}
	return status, out.String(), problem.String()
}

// said reports how many messages of the machine hold text.
func said(m *machine, text string) int {
	n := 0
	for _, message := range m.ui.Messages() {
		if strings.Contains(message.Text, text) {
			n++
		}
	}
	return n
}

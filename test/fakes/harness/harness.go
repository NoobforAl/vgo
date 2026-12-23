// Package harness runs commands on a temporary project whose machines belong to
// the fake provider. It is for tests only.
package harness

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/process/processtest"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/ui"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
	"github.com/NoobforAl/vgo/test/fakes"
)

// Single is a project of one machine.
const Single = `Vagrant.configure("2") do |c|
  c.vm.box = "b"
end
`

// Multi is a project of three machines: "web1", the primary "db" and "web2",
// which "up" leaves out unless it is named.
const Multi = `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.define "web1"
  c.vm.define "db", primary: true
  c.vm.define "web2", autostart: false
end
`

// Harness is one temporary project and what its commands see.
type Harness struct {
	t    testing.TB
	Root string
	// Env is the whole environment of the commands.
	Env      map[string]string
	World    *fakes.World
	Registry *plugin.Registry
	// Runner runs the programs. It starts as an empty processtest.Fake.
	Runner process.Runner
	// OS is what the commands take the host to be.
	OS string
	// Free is the free space of every drive.
	Free uint64

	// Answers are given to questions, in order, by the next Run.
	Answers []string
	// CPUs is how many processors the host has; 0 means that it does not say.
	CPUs int
	// NoTTY makes the next runs unable to ask.
	NoTTY bool
	// Interrupt is passed on to the commands.
	Interrupt chan struct{}
	// PluginTypes is passed on to the commands, as if plugins were installed.
	PluginTypes config.PluginTypes

	// UI and Stdout hold what the last Run said.
	UI       *uitest.Recorder
	Stdout   *bytes.Buffer
	Scrubber *secrets.Scrubber
}

// New makes a project from the Vagrantfile, with the provider "fake". An empty
// Vagrantfile makes an empty directory.
func New(t testing.TB, vagrantfile string) *Harness {
	t.Helper()
	root := t.TempDir()
	t.Cleanup(func() { removeAll(t, root) })
	h := &Harness{
		t: t, Root: root, OS: "linux", Free: 1 << 50,
		Env:       map[string]string{"VGO_HOME": filepath.Join(root, "home")},
		World:     &fakes.World{},
		Registry:  &plugin.Registry{},
		Runner:    &processtest.Fake{},
		Interrupt: make(chan struct{}),
		Scrubber:  &secrets.Scrubber{},
	}
	if vagrantfile != "" {
		h.Write("Vagrantfile", vagrantfile)
	}
	if err := h.Registry.RegisterProvider(h.World.Descriptor("fake")); err != nil {
		t.Fatal(err)
	}
	return h
}

// removeAll empties the directory of a test. On Windows a virus scanner can keep
// a deleted file in its directory for a moment, which the cleanup of TempDir
// does not wait for.
func removeAll(t testing.TB, dir string) {
	var err error
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if err = os.RemoveAll(dir); err == nil {
			return
		}
	}
	t.Errorf("remove the test directory: %v", err)
}

// Write puts a file in the project directory.
func (h *Harness) Write(name, content string) string {
	h.t.Helper()
	path := filepath.Join(h.Root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		h.t.Fatal(err)
	}
	return path
}

// Platform is the host the commands see.
func (h *Harness) Platform() platform.Platform {
	return platform.Platform{
		OS:          h.OS,
		Arch:        "amd64",
		LookupEnv:   func(k string) (string, bool) { v, ok := h.Env[k]; return v, ok },
		UserHomeDir: func() (string, error) { return h.Root, nil },
		Getwd:       func() (string, error) { return h.Root, nil },
		DiskFree:    func(string) (uint64, error) { return h.Free, nil },
		CPUs:        func() int { return h.CPUs },
	}
}

// Run runs a command and returns its exit status and error. It fails the test if
// an error comes with the status 0.
func (h *Harness) Run(cmd cli.Command, args ...string) (int, error) {
	h.t.Helper()
	h.UI, h.Stdout = &uitest.Recorder{Answers: h.Answers}, &bytes.Buffer{}
	h.Answers = nil
	var said ui.UI = h.UI
	if h.NoTTY {
		said = noTTY{h.UI}
	}
	code, err := cmd.Run(context.Background(), &cli.Invocation{
		Args: args, UI: said, Progress: ui.Discard, Scrubber: h.Scrubber, Platform: h.Platform(),
		Runner: h.Runner, Interrupt: h.Interrupt, PluginTypes: h.PluginTypes,
		Stdin: strings.NewReader(""), Stdout: h.Stdout, Stderr: io.Discard,
	})
	if err != nil && code == 0 {
		h.t.Errorf("%s %v: exit 0 with error %v", cmd.Name, args, err)
	}
	return code, err
}

// OK runs a command that must succeed.
func (h *Harness) OK(cmd cli.Command, args ...string) {
	h.t.Helper()
	if code, err := h.Run(cmd, args...); err != nil || code != 0 {
		h.t.Fatalf("%s %v: exit %d, error %v\n%s", cmd.Name, args, code, err, h.UI.Text())
	}
}

// Expect checks that the last Run said every part.
func (h *Harness) Expect(parts ...string) {
	h.t.Helper()
	for _, part := range parts {
		if !strings.Contains(h.UI.Text(), part) {
			h.t.Errorf("output does not contain %q:\n%s", part, h.UI.Text())
		}
	}
}

// Questions returns what the last Run asked.
func (h *Harness) Questions() []string {
	var out []string
	for _, m := range h.UI.Messages() {
		if m.Kind == "ask" {
			out = append(out, m.Text)
		}
	}
	return out
}

// noTTY is a UI that cannot ask.
type noTTY struct{ ui.UI }

func (noTTY) Interactive() bool          { return false }
func (noTTY) Ask(string) (string, error) { return "", ui.ErrNotInteractive }
func (noTTY) AskSecret(context.Context, string) ([]byte, error) {
	return nil, ui.ErrNotInteractive
}
func (n noTTY) Prefixed(t string) ui.UI { return noTTY{n.UI.Prefixed(t)} }

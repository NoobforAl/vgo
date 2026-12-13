package provision

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/pluginhost"
	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/pkg/sdk"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

// The test binary is the plugin when vgo starts it as one.
func TestMain(m *testing.M) {
	if os.Getenv(pluginproto.CookieEnv) == pluginproto.Cookie {
		sdk.Serve(sdk.Plugin{Name: "probe", Version: "1", Provisioners: []sdk.ProvisionerFactory{
			{Type: "greet", New: func() sdk.Provisioner { return &greeter{} }},
		}})
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// greeter is the provisioner of the plugin.
type greeter struct{ settings sdk.Values }

func (g *greeter) Configure(ctx context.Context, settings sdk.Values) error {
	for key := range settings {
		if !slices.Contains([]string{"text", "count", "list", "table", "fail", "hang"}, key) {
			return fmt.Errorf("greet does not know the setting %q", key)
		}
	}
	if settings["hang"] == true {
		fmt.Println("hanging")
		<-ctx.Done()
		return ctx.Err()
	}
	if _, ok := settings["text"].(string); !ok {
		return errors.New("greet needs a text")
	}
	g.settings = settings
	return nil
}

func (g *greeter) Provision(ctx context.Context, m sdk.Machine) error {
	fmt.Println("printed by the plugin")
	m.Output(fmt.Sprintf("greeting %s on %s: %#v %#v %#v", m.Name(), m.Provider(),
		g.settings["count"], g.settings["list"], g.settings["table"]))
	if g.settings["fail"] == true {
		return errors.New("the greeting went wrong")
	}
	var out strings.Builder
	status, err := m.Execute(ctx, sdk.GuestCommand{
		Line: "greet " + g.settings["text"].(string), Sudo: true, Stdout: &out, Stderr: io.Discard,
	})
	if err != nil {
		return err
	}
	m.Output(fmt.Sprintf("status %d, said %s", status, out.String()))
	return m.Upload(ctx, os.Args[0], "/greeting")
}

// installed stands for the plugins the user installed. It starts the test binary.
type installed struct {
	broken error // what starting it says

	mu               sync.Mutex
	started, stopped int
	hanging          chan struct{} // told that the plugin hangs
}

func (*installed) ProvisionerTypes() []string { return []string{"greet"} }

func (i *installed) Provisioner(ctx context.Context, kind string, log func(string)) (sdk.Provisioner, func() error, error) {
	if i.broken != nil {
		return nil, nil, i.broken
	}
	client, err := pluginhost.Start(ctx, pluginhost.Options{Path: os.Args[0], Log: func(line string) {
		if line == "hanging" && i.hanging != nil {
			i.hanging <- struct{}{}
		}
		log(line)
	}})
	if err != nil {
		return nil, nil, err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.started++
	return client.Provisioner(kind), func() error {
		i.mu.Lock()
		defer i.mu.Unlock()
		i.stopped++
		return client.Close()
	}, nil
}

func (i *installed) count(t *testing.T, want int) {
	t.Helper()
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.started != want || i.stopped != want {
		t.Errorf("started %d and stopped %d plugins, want %d", i.started, i.stopped, want)
	}
}

// pluggedSetup is setup with the plugin installed; file is the project file.
func pluggedSetup(t *testing.T, o Options, name, content string) *fixture {
	t.Helper()
	h := harness.New(t, "")
	h.PluginTypes = config.PluginTypes{Provisioners: []string{"greet"}}
	h.Write(name, content)
	m, said := remote.Machine(t, h, "fake")
	o.Platform = h.Platform()
	o.Scrubber = h.Scrubber
	comm := &remote.Communicator{Answer: func(core.GuestCommand) remote.Reply { return remote.Reply{Stdout: "hello back"} }}
	return &fixture{h: h, m: m, said: said, comm: comm, guest: &remote.Guest{}, run: New(o)}
}

func greetSetup(t *testing.T, plugins pluginhost.Provisioners, lines ...string) *fixture {
	t.Helper()
	return pluggedSetup(t, Options{Plugins: plugins}, "Vagrantfile", vagrantfile(lines...))
}

func TestPluginProvisions(t *testing.T) {
	for name, file := range map[string]string{
		"Vagrantfile": vagrantfile(
			`config.vm.provision "first", type: "shell", inline: "true"`,
			`config.vm.provision "last", type: "shell", inline: "true", after: :all`,
			`config.vm.provision "g", type: "greet", text: "world" do |g|`,
			`  g.count = 3`,
			`  g.list = ["a", :b]`,
			`  g.table.key = true`,
			`end`),
		"Vagrantfile.hcl": `vm {
  box = "b"
  provision "shell" "first" { inline = "true" }
  provision "shell" "last" {
    inline = "true"
    after  = "all"
  }
  provision "greet" "g" {
    text  = "world"
    count = 3
    list  = ["a", "b"]
    table {
      key = true
    }
  }
}
`,
	} {
		t.Run(name, func(t *testing.T) {
			plugins := &installed{}
			f := pluggedSetup(t, Options{Plugins: plugins}, name, file)
			if err := f.run.Check(t.Context(), f.m, core.ProvisionRequest{}); err != nil {
				t.Fatal(err)
			}
			plugins.count(t, 1)
			if events := f.comm.Events(); len(events) != 0 {
				t.Fatalf("Check reached the machine: %v", events)
			}

			if err := f.provision(core.ProvisionRequest{}); err != nil {
				t.Fatal(err)
			}
			plugins.count(t, 2)
			events := f.comm.Events()
			greeted := slices.Index(events, "sudo greet world")
			sent := slices.Index(events, "upload /greeting")
			if greeted < 1 || sent != greeted+1 || sent == len(events)-1 || slices.Contains(events, "close") {
				t.Errorf("events %v", events)
			}
			said := f.said.Text()
			for _, want := range []string{
				"Running provisioner: g (greet)...", "printed by the plugin",
				`greeting default on fake: 3 []interface {}{"a", "b"} map[string]interface {}{"key":true}`,
				"status 0, said hello back",
			} {
				if !strings.Contains(said, want) {
					t.Errorf("%q is not in:\n%s", want, said)
				}
			}
		})
	}
}

func TestPluginRefusesSettings(t *testing.T) {
	for _, tt := range []struct{ line, words string }{
		{`config.vm.provision "g", type: "greet"`, "greet needs a text"},
		{`config.vm.provision "g", type: "greet", text: "x", tpyo: 1`, `greet does not know the setting "tpyo"`},
	} {
		plugins := &installed{}
		f := greetSetup(t, plugins, `config.vm.provision "shell", inline: "true"`, tt.line)
		err := f.run.Check(t.Context(), f.m, core.ProvisionRequest{})
		if !errors.Is(err, ErrPlugin) {
			t.Fatalf("%s: %v", tt.line, err)
		}
		for _, want := range []string{`"g"`, `"greet"`, "refused its settings", tt.words} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q is not in %q", want, err)
			}
		}
		plugins.count(t, 1)
		if events := f.comm.Events(); len(events) != 0 {
			t.Errorf("events %v", events)
		}
	}
}

func TestPluginFails(t *testing.T) {
	line := `config.vm.provision "g", type: "greet", text: "x", fail: true`
	plugins := &installed{}
	f := greetSetup(t, plugins, line, `config.vm.provision "shell", inline: "true"`)
	err := f.provision(core.ProvisionRequest{})
	if !errors.Is(err, ErrPlugin) || !strings.Contains(err.Error(), "the greeting went wrong") ||
		!strings.Contains(err.Error(), `"g"`) {
		t.Errorf("Provision: %v", err)
	}
	plugins.count(t, 1)
	if events := f.comm.Events(); len(events) != 0 {
		t.Errorf("went on after the failure: %v", events)
	}

	broken := errors.New("the program is gone")
	f = greetSetup(t, &installed{broken: broken}, line)
	for name, err := range map[string]error{
		"Check": f.run.Check(t.Context(), f.m, core.ProvisionRequest{}),
		"Run":   f.provision(core.ProvisionRequest{}),
	} {
		if !errors.Is(err, ErrPlugin) || !errors.Is(err, broken) || !strings.Contains(err.Error(), "could not be started") {
			t.Errorf("%s: %v", name, err)
		}
	}

	// Without the plugin there is nothing that could run it.
	f = greetSetup(t, nil, line)
	for name, err := range map[string]error{
		"Check": f.run.Check(t.Context(), f.m, core.ProvisionRequest{}),
		"Run":   f.provision(core.ProvisionRequest{}),
	} {
		if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "No installed plugin") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPluginNotSelected(t *testing.T) {
	plugins := &installed{}
	f := greetSetup(t, plugins,
		`config.vm.provision "shell", inline: "true"`,
		`config.vm.provision "g", type: "greet"`,
		`config.vm.provision "quiet", type: "greet", run: "never"`)
	for _, req := range []core.ProvisionRequest{
		{Mode: core.ProvisionDisabled},
		{Only: []string{"shell"}},
	} {
		if err := f.run.Check(t.Context(), f.m, req); err != nil {
			t.Errorf("%+v: %v", req, err)
		}
		if err := f.provision(req); err != nil {
			t.Errorf("%+v: %v", req, err)
		}
	}
	plugins.count(t, 0)
}

func TestPluginIsInterrupted(t *testing.T) {
	line := `config.vm.provision "g", type: "greet", hang: true`

	t.Run("context", func(t *testing.T) {
		plugins := &installed{hanging: make(chan struct{}, 1)}
		f := greetSetup(t, plugins, line)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			<-plugins.hanging
			cancel()
		}()
		if err := f.run.Check(ctx, f.m, core.ProvisionRequest{}); !errors.Is(err, context.Canceled) {
			t.Errorf("Check: %v", err)
		}
		plugins.count(t, 1)
	})

	// The first Ctrl-C leaves the context alone.
	t.Run("action", func(t *testing.T) {
		plugins := &installed{hanging: make(chan struct{}, 1)}
		f := greetSetup(t, plugins, line)
		interrupt := make(chan struct{})
		go func() {
			<-plugins.hanging
			close(interrupt)
		}()
		check := action.Step{ID: "check", New: func() action.Middleware {
			return step(func(ctx context.Context) error {
				return f.run.Check(ctx, f.m, core.ProvisionRequest{})
			})
		}}
		err := action.Runner{Interrupt: interrupt}.Run(t.Context(), &action.Run{}, action.Chain{check})
		if !errors.Is(err, action.ErrInterrupted) {
			t.Errorf("Check: %v", err)
		}
		plugins.count(t, 1)
	})
}

type step func(context.Context) error

func (s step) Call(ctx context.Context, _ *action.Run, _ action.Next) error { return s(ctx) }

package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// behave tells the test binary how to behave when it is started as a plugin.
const behave = "VGO_TEST_PLUGIN"

func TestMain(m *testing.M) {
	if os.Getenv(pluginproto.CookieEnv) == pluginproto.Cookie {
		if os.Getenv(behave) == "silent" {
			os.Exit(0)
		}
		sdk.Serve(testPlugin())
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type command struct {
	name string
	run  func(ctx context.Context, env sdk.Env, args []string) (int, error)
}

func (c command) Info() sdk.CommandInfo {
	return sdk.CommandInfo{Name: c.name, Synopsis: "does " + c.name}
}

func (c command) Run(ctx context.Context, env sdk.Env, args []string) (int, error) {
	return c.run(ctx, env, args)
}

type provisionerFunc struct{ settings sdk.Values }

func (p *provisionerFunc) Configure(_ context.Context, settings sdk.Values) error {
	if settings["refuse"] != nil {
		return errors.New("that setting is refused")
	}
	p.settings = settings
	return nil
}

func (p *provisionerFunc) Provision(ctx context.Context, m sdk.Machine) error {
	m.Output(fmt.Sprintf("%s count=%T/%v", m.Name(), p.settings["count"], p.settings["count"]))
	if ratio, ok := p.settings["ratio"]; ok {
		list, _ := ratio.([]any)
		for _, v := range list {
			m.Output(fmt.Sprintf("ratio=%T/%v", v, v))
		}
	}
	status, err := m.Execute(ctx, sdk.GuestCommand{Line: "true"})
	if err != nil || status != 0 {
		return fmt.Errorf("status %d: %w", status, err)
	}
	return nil
}

type folders struct{}

func (folders) Usable(_ context.Context, m sdk.Machine) error {
	if m.Provider() != "fake" {
		return errors.New("only fake machines")
	}
	return nil
}

func (folders) Enable(_ context.Context, m sdk.Machine, list []sdk.Folder) error {
	for _, f := range list {
		m.Output(f.ID + " " + f.HostPath + " " + f.GuestPath + " " + fmt.Sprint(f.Options["level"]))
	}
	return nil
}

func testPlugin() sdk.Plugin {
	return sdk.Plugin{
		Name:    "probe",
		Version: "1.2.3",
		Commands: []sdk.Command{
			command{"greet", func(ctx context.Context, env sdk.Env, args []string) (int, error) {
				fmt.Println("printed, not sent as protocol")
				env.Output("args " + strings.Join(args, ","))
				env.Error("dir " + env.ProjectDir())
				machines, err := env.Machines(ctx)
				if err != nil {
					return 1, err
				}
				for _, m := range machines {
					var out, said strings.Builder
					status, err := m.Execute(ctx, sdk.GuestCommand{Line: "uname", Sudo: true, Stdout: &out, Stderr: &said})
					if err != nil {
						return 1, err
					}
					if err := m.Upload(ctx, "from", "to"); err != nil {
						return 1, err
					}
					env.Output(fmt.Sprintf("%s: %d %q %q", m.Name(), status, out.String(), said.String()))
				}
				return 3, nil
			}},
			command{"fail", func(context.Context, sdk.Env, []string) (int, error) {
				return 0, errors.New("it did not work")
			}},
			command{"panic", func(context.Context, sdk.Env, []string) (int, error) {
				panic("oh no")
			}},
			command{"wait", func(ctx context.Context, env sdk.Env, _ []string) (int, error) {
				env.Output("waiting")
				<-ctx.Done()
				return 0, ctx.Err()
			}},
			command{"crash", func(context.Context, sdk.Env, []string) (int, error) {
				fmt.Fprintln(os.Stderr, "going down")
				os.Exit(7)
				return 0, nil
			}},
		},
		Provisioners:  []sdk.ProvisionerFactory{{Type: "probe", New: func() sdk.Provisioner { return &provisionerFunc{} }}},
		SyncedFolders: []sdk.SyncedFolderFactory{{Type: "probefs", New: func() sdk.SyncedFolder { return folders{} }}},
		Providers: []sdk.ProviderFactory{{
			Type: "probevm", New: func() sdk.Provider { return probeProvider{} }, BoxFormats: []string{"x"},
		}},
	}
}

// recorder is an sdk.Env and the output of its machines.
type recorder struct {
	mu       sync.Mutex
	lines    []string
	machines []sdk.Machine
	said     chan string // if set, receives every line
}

func (r *recorder) add(line string) {
	r.mu.Lock()
	r.lines = append(r.lines, line)
	r.mu.Unlock()
	if r.said != nil {
		r.said <- line
	}
}

func (r *recorder) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.lines, "\n")
}

func (r *recorder) Output(msg string)  { r.add("out: " + msg) }
func (r *recorder) Error(msg string)   { r.add("err: " + msg) }
func (r *recorder) ProjectDir() string { return "/project" }
func (r *recorder) Machines(context.Context) ([]sdk.Machine, error) {
	return r.machines, nil
}

// guest is a communicator that records.
type guest struct {
	core.Communicator
	r *recorder
}

func (g guest) Execute(_ context.Context, c core.GuestCommand) (int, error) {
	g.r.add(fmt.Sprintf("execute %q sudo=%v", c.Line, c.Sudo))
	if c.Line == "uname" {
		_, _ = io.WriteString(c.Stdout, "Linux\n")
		_, _ = io.WriteString(c.Stderr, "warning")
	}
	return 0, nil
}

func (g guest) Upload(_ context.Context, from, to string) error {
	g.r.add("upload " + from + " " + to)
	return nil
}

func (g guest) Close() error { g.r.add("close"); return nil }

func fakeMachine(r *recorder, name string) *Machine {
	return &Machine{
		MachineName: name, ProviderName: "fake",
		Say:     func(s string) { r.add("say " + name + ": " + s) },
		Connect: func(context.Context) (core.Communicator, error) { return guest{r: r}, nil },
	}
}

func start(t *testing.T, log func(string)) *Client {
	t.Helper()
	c, err := Start(t.Context(), Options{Path: os.Args[0], Log: log})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestDescribeAndCommand(t *testing.T) {
	var mu sync.Mutex
	var logged []string
	c := start(t, func(line string) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, line)
	})

	d := c.Description()
	if d.Name != "probe" || d.Version != "1.2.3" || len(d.Commands) != 5 ||
		!slices.Equal(d.Provisioners, []string{"probe"}) || !slices.Equal(d.SyncedFolders, []string{"probefs"}) {
		t.Fatalf("description: %+v", d)
	}

	r := &recorder{}
	m := fakeMachine(r, "web")
	r.machines = []sdk.Machine{m}
	status, err := c.RunCommand(t.Context(), r, "greet", []string{"a", "--b"})
	if err != nil || status != 3 {
		t.Fatalf("status %d, %v", status, err)
	}
	want := []string{
		"out: args a,--b",
		"err: dir /project",
		`execute "uname" sudo=true`,
		"upload from to",
		`out: web: 0 "Linux\n" "warning"`,
	}
	if got := r.text(); got != strings.Join(want, "\n") {
		t.Errorf("got:\n%s", got)
	}
	if err := m.Close(); err != nil || !strings.HasSuffix(r.text(), "close") {
		t.Errorf("close: %v\n%s", err, r.text())
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(logged, "printed, not sent as protocol") {
		t.Errorf("logged: %q", logged)
	}
}

func TestCommandFailures(t *testing.T) {
	c := start(t, nil)
	r := &recorder{}
	for name, want := range map[string]string{
		"fail":    "it did not work",
		"panic":   "oh no",
		"missing": "no command",
	} {
		if _, err := c.RunCommand(t.Context(), r, name, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The plugin is still there.
	if _, err := c.RunCommand(t.Context(), r, "greet", nil); err != nil {
		t.Errorf("after the failures: %v", err)
	}
}

func TestCancel(t *testing.T) {
	c := start(t, nil)
	r := &recorder{said: make(chan string, 8)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		<-r.said
		cancel()
	}()
	began := time.Now()
	if _, err := c.RunCommand(ctx, r, "wait", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if time.Since(began) > 4*time.Second {
		t.Errorf("the plugin was not told to stop: %v", time.Since(began))
	}
}

func TestCrash(t *testing.T) {
	var logged []string
	c, err := Start(t.Context(), Options{Path: os.Args[0], Log: func(s string) { logged = append(logged, s) }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.RunCommand(t.Context(), &recorder{}, "crash", nil); !errors.Is(err, pluginproto.ErrClosed) {
		t.Errorf("got %v", err)
	}
	if err := c.Close(); err == nil {
		t.Error("a plugin that crashed ended with no error")
	}
	if !slices.Contains(logged, "going down") {
		t.Errorf("logged: %q", logged)
	}
}

func TestProvisionerAndFolders(t *testing.T) {
	c := start(t, nil)
	r := &recorder{}
	m := fakeMachine(r, "db")

	p := c.Provisioner("probe")
	if err := p.Configure(t.Context(), sdk.Values{"refuse": true}); err == nil || err.Error() != "that setting is refused" {
		t.Errorf("configure: %v", err)
	}
	if err := p.Provision(t.Context(), m); err == nil {
		t.Error("an unconfigured provisioner ran")
	}
	// A whole float stays a float, and a whole number a whole number.
	ratios := []any{2.0, 0.5, -1e300, int64(2)}
	if err := p.Configure(t.Context(), sdk.Values{"count": 3, "ratio": ratios}); err != nil {
		t.Fatal(err)
	}
	if err := p.Provision(t.Context(), m); err != nil {
		t.Fatal(err)
	}

	f := c.SyncedFolder("probefs")
	if err := f.Usable(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if err := f.Enable(t.Context(), m, []sdk.Folder{{ID: "v", HostPath: "/h", GuestPath: "/g", Options: sdk.Values{"level": 2}}}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"say db: db count=int64/3",
		"say db: ratio=float64/2",
		"say db: ratio=float64/0.5",
		"say db: ratio=float64/-1e+300",
		"say db: ratio=int64/2",
		`execute "true" sudo=false`,
		"say db: v /h /g 2",
	}
	if got := r.text(); got != strings.Join(want, "\n") {
		t.Errorf("got:\n%s", got)
	}
}

func TestNotAPlugin(t *testing.T) {
	t.Setenv(behave, "silent")
	_, err := Start(t.Context(), Options{Path: os.Args[0]})
	if !errors.Is(err, ErrStart) || !strings.Contains(err.Error(), "ended without answering") {
		t.Errorf("got %v", err)
	}
	if _, err := Start(t.Context(), Options{Path: "no-such-program"}); !errors.Is(err, ErrStart) {
		t.Errorf("missing program: %v", err)
	}
}

// describer answers every call with d.
func describer(t *testing.T, in io.ReadCloser, out io.WriteCloser, d pluginproto.Description) *pluginproto.Peer {
	return pluginproto.NewPeer(t.Context(), in, out,
		func(context.Context, string, json.RawMessage) (any, error) { return d, nil })
}

func TestOtherProtocol(t *testing.T) {
	fromPlugin, toHost := io.Pipe()
	fromHost, toPlugin := io.Pipe()
	other := describer(t, fromHost, toHost, pluginproto.Description{Protocol: pluginproto.Version + 1, Name: "new"})
	stopped := false
	_, err := connect(t.Context(), "new-plugin", fromPlugin, toPlugin, func() error {
		stopped = true
		return errors.Join(toPlugin.Close(), toHost.Close())
	})
	<-other.Done()
	if !errors.Is(err, ErrProtocol) || !stopped {
		t.Errorf("got %v, stopped %v", err, stopped)
	}
}

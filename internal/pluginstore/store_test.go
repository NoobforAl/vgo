package pluginstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/pluginhost"
	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/process/processtest"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// behave says which plugin the test binary is when it is being installed. Once
// installed, the name of its program says it.
const behave = "VGO_TEST_PLUGIN"

func TestMain(m *testing.M) {
	if os.Getenv(pluginproto.CookieEnv) != pluginproto.Cookie {
		os.Exit(m.Run())
	}
	which := os.Getenv(behave)
	base := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if name, installed := strings.CutPrefix(base, "vgo-plugin-"); installed {
		which = name
	}
	serveTestPlugin(which)
	os.Exit(0)
}

type testCommand string

func (c testCommand) Info() sdk.CommandInfo { return sdk.CommandInfo{Name: string(c)} }

func (c testCommand) Run(context.Context, sdk.Env, []string) (int, error) { return 0, nil }

type testProvisioner struct{ settings sdk.Values }

func (p *testProvisioner) Configure(_ context.Context, settings sdk.Values) error {
	if settings["refuse"] != nil {
		return errors.New("that setting is refused")
	}
	p.settings = settings
	return nil
}

func (p *testProvisioner) Provision(ctx context.Context, m sdk.Machine) error {
	_, err := m.Execute(ctx, sdk.GuestCommand{Line: fmt.Sprint("say ", p.settings["word"])})
	return err
}

type testFolder struct{}

func (testFolder) Usable(context.Context, sdk.Machine) error { return errors.New("not today") }

func (testFolder) Enable(ctx context.Context, m sdk.Machine, list []sdk.Folder) error {
	for _, f := range list {
		if err := m.Upload(ctx, f.HostPath, f.GuestPath); err != nil {
			return err
		}
	}
	return nil
}

// build makes a plugin that has the names.
func build(name string, commands, provisioners, folders []string) sdk.Plugin {
	p := sdk.Plugin{Name: name, Version: "1.0.0"}
	if v := os.Getenv("VGO_TEST_VERSION"); v != "" {
		p.Version = v
	}
	for _, c := range commands {
		p.Commands = append(p.Commands, testCommand(c))
	}
	for _, t := range provisioners {
		p.Provisioners = append(p.Provisioners, sdk.ProvisionerFactory{
			Type: t, New: func() sdk.Provisioner { return &testProvisioner{} },
		})
	}
	for _, t := range folders {
		p.SyncedFolders = append(p.SyncedFolders, sdk.SyncedFolderFactory{
			Type: t, New: func() sdk.SyncedFolder { return testFolder{} },
		})
	}
	return p
}

func withProviders(name string, types ...string) sdk.Plugin {
	p := build(name, nil, nil, nil)
	for _, t := range types {
		p.Providers = append(p.Providers, sdk.ProviderFactory{
			Type: t, New: func() sdk.Provider { return struct{ sdk.Provider }{} }, BoxFormats: list("virtualbox"),
		})
	}
	return p
}

func list(s ...string) []string { return s }

func serveTestPlugin(which string) {
	plugins := map[string]func() sdk.Plugin{
		"alpha": func() sdk.Plugin { return build("alpha", list("hello"), list("alpha-prov"), list("alphafs")) },
		"gamma": func() sdk.Plugin { return withProviders("gamma", "gamma-vm") },
		"beta":  func() sdk.Plugin { return build("beta", list("bye"), list("beta-prov"), nil) },
		// Another alpha that may not be installed.
		"alpha-bad": func() sdk.Plugin { return build("alpha", list("hello", "up"), nil, nil) },

		"builtin-command":     func() sdk.Plugin { return build("x", list("status"), nil, nil) },
		"builtin-alias":       func() sdk.Plugin { return build("x", list("plugins"), nil, nil) },
		"builtin-provisioner": func() sdk.Plugin { return build("x", nil, list("shell"), nil) },
		"builtin-folder":      func() sdk.Plugin { return build("x", nil, nil, list("rsync")) },
		"builtin-provider":    func() sdk.Plugin { return withProviders("x", "docker") },
		"planned-provider":    func() sdk.Plugin { return withProviders("x", "libvirt") },
		"taken-provider":      func() sdk.Plugin { return withProviders("x", "gamma-vm") },
		"taken-command":       func() sdk.Plugin { return build("x", list("hello"), nil, nil) },
		"taken-provisioner":   func() sdk.Plugin { return build("x", nil, list("alpha-prov"), nil) },
		"taken-folder":        func() sdk.Plugin { return build("x", nil, nil, list("alphafs")) },
		// Each process is another plugin, and all want the command "race".
		"racer": func() sdk.Plugin { return build("racer-"+strconv.Itoa(os.Getpid()), list("race"), nil, nil) },
	}
	if p, ok := plugins[which]; ok {
		sdk.Serve(p())
		return
	}
	// Plugins that pkg/sdk would not let through.
	raw := map[string]pluginproto.Description{
		"bad-name":    {Name: "../escape"},
		"no-name":     {},
		"bad-command": {Name: "x", Commands: []pluginproto.Command{{Name: "Not Good"}}},
		"bad-type":    {Name: "x", Provisioners: []string{"a b"}},
		"twice":       {Name: "x", SyncedFolders: []string{"a", "a"}},
	}
	d, ok := raw[which]
	if !ok {
		return // "silent": ends without answering
	}
	d.Protocol = pluginproto.Version
	peer := pluginproto.NewPeer(context.Background(), os.Stdin, os.Stdout,
		func(context.Context, string, json.RawMessage) (any, error) { return d, nil })
	<-peer.Done()
}

func testPlatform(home string) platform.Platform {
	p := platform.Host()
	p.LookupEnv = func(key string) (string, bool) {
		if key == "VGO_HOME" {
			return home, true
		}
		return "", false
	}
	return p
}

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	return New(Options{Platform: testPlatform(home), Runner: process.Exec{}}), home
}

// install installs the test binary as the plugin that which names.
func install(t *testing.T, s *Store, which string) (Plugin, bool, error) {
	t.Helper()
	t.Setenv(behave, which)
	return s.Install(t.Context(), os.Args[0], nil)
}

func mustInstall(t *testing.T, s *Store, which string) Plugin {
	t.Helper()
	p, _, err := install(t, s, which)
	if err != nil {
		t.Fatalf("install %s: %v", which, err)
	}
	return p
}

func names(t *testing.T, s *Store) []string {
	t.Helper()
	plugins, warnings, err := s.List()
	if err != nil || len(warnings) > 0 {
		t.Fatalf("list: %v %q", err, warnings)
	}
	var out []string
	for _, p := range plugins {
		out = append(out, p.Name+" "+p.Version)
	}
	return out
}

// entries returns what is in the plugins directory.
func entries(t *testing.T, home string) []string {
	t.Helper()
	found, err := os.ReadDir(filepath.Join(home, "plugins"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range found {
		out = append(out, e.Name())
	}
	return out
}

// guest records what is done in a machine.
type guest struct {
	core.Communicator
	did *[]string
}

func (g guest) Execute(_ context.Context, c core.GuestCommand) (int, error) {
	*g.did = append(*g.did, "execute "+c.Line)
	return 0, nil
}

func (g guest) Upload(_ context.Context, from, to string) error {
	*g.did = append(*g.did, "upload "+from+" "+to)
	return nil
}

func (guest) Close() error { return nil }

func TestInstallListUseUninstall(t *testing.T) {
	s, home := newStore(t)
	if got := names(t, s); got != nil {
		t.Fatalf("a new home has %q", got)
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("listing wrote the home: %v", err)
	}

	p, replaced, err := install(t, s, "alpha")
	if err != nil || replaced {
		t.Fatal(replaced, err)
	}
	mustInstall(t, s, "beta")
	if got := names(t, s); !slices.Equal(got, list("alpha 1.0.0", "beta 1.0.0")) {
		t.Fatalf("list: %q", got)
	}
	if want := filepath.Join(home, "plugins", "alpha"); filepath.Dir(p.Path()) != want {
		t.Errorf("program in %s, want %s", p.Path(), want)
	}
	if _, err := os.Stat(filepath.Join(home, "vgo-state.json")); err != nil {
		t.Errorf("the home is not marked: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(home, "plugins", "alpha", RecordName))
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{fmt.Sprintf(`"protocol": %d`, pluginproto.Oldest), `"name": "alpha"`, `"program": "vgo-plugin-alpha`, `"alpha-prov"`, `"alphafs"`, `"hello"`} {
		if !strings.Contains(string(data), part) {
			t.Errorf("the record has no %s:\n%s", part, data)
		}
	}
	if got := s.ProvisionerTypes(); !slices.Equal(got, list("alpha-prov", "beta-prov")) {
		t.Errorf("provisioner types: %q", got)
	}
	if got := s.FolderTypes(); !slices.Equal(got, list("alphafs")) {
		t.Errorf("folder types: %q", got)
	}

	var did []string
	m := &pluginhost.Machine{
		MachineName: "web", ProviderName: "fake",
		Connect: func(context.Context) (core.Communicator, error) { return guest{did: &did}, nil },
	}
	prov, stop, err := s.Provisioner(t.Context(), "alpha-prov", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := prov.Configure(t.Context(), sdk.Values{"refuse": true}); err == nil ||
		err.Error() != `plugin "alpha": that setting is refused` {
		t.Errorf("configure: %v", err)
	}
	if err := prov.Configure(t.Context(), sdk.Values{"word": "hi"}); err != nil {
		t.Fatal(err)
	}
	if err := prov.Provision(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	folder, stop, err := s.SyncedFolder(t.Context(), "alphafs", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := folder.Usable(t.Context(), m); err == nil || err.Error() != `plugin "alpha": not today` {
		t.Errorf("usable: %v", err)
	}
	if err := folder.Enable(t.Context(), m, []sdk.Folder{{ID: "v", HostPath: "/h", GuestPath: "/g"}}); err != nil {
		t.Fatal(err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(did, list("execute say hi", "upload /h /g")) {
		t.Errorf("the guest saw %q", did)
	}

	for _, kind := range list("missing", "shell") {
		if _, _, err := s.Provisioner(t.Context(), kind, nil); !errors.Is(err, ErrNoType) {
			t.Errorf("provisioner %q: %v", kind, err)
		}
	}
	if _, _, err := s.SyncedFolder(t.Context(), "beta-prov", nil); !errors.Is(err, ErrNoType) {
		t.Errorf("folder of a provisioner type: %v", err)
	}

	if err := s.Uninstall(t.Context(), "alpha"); err != nil {
		t.Fatal(err)
	}
	if got := names(t, s); !slices.Equal(got, list("beta 1.0.0")) {
		t.Errorf("after uninstall: %q", got)
	}
	if got := entries(t, home); !slices.Equal(got, list("beta")) {
		t.Errorf("left behind: %q", got)
	}
	for _, name := range list("alpha", "never", "../beta", "", ".") {
		if err := s.Uninstall(t.Context(), name); !errors.Is(err, ErrNotInstalled) {
			t.Errorf("uninstall %q: %v", name, err)
		}
	}
}

func TestReplace(t *testing.T) {
	s, home := newStore(t)
	mustInstall(t, s, "alpha")
	t.Setenv("VGO_TEST_VERSION", "2.0.0")
	_, replaced, err := install(t, s, "alpha")
	if err != nil || !replaced {
		t.Fatal(replaced, err)
	}
	if got := names(t, s); !slices.Equal(got, list("alpha 2.0.0")) {
		t.Errorf("list: %q", got)
	}
	if got := entries(t, home); !slices.Equal(got, list("alpha")) {
		t.Errorf("left behind: %q", got)
	}
}

func TestFailedInstallKeepsTheOldOne(t *testing.T) {
	s, home := newStore(t)
	p := mustInstall(t, s, "alpha")
	before, err := os.ReadFile(filepath.Join(filepath.Dir(p.Path()), RecordName))
	if err != nil {
		t.Fatal(err)
	}
	notAProgram := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notAProgram, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := goProject(t, "package main\n\nfunc main() { nonsense() }\n")

	for _, tt := range []struct {
		which, source string
		want          error
	}{
		{"alpha-bad", os.Args[0], ErrConflict},
		{"silent", os.Args[0], pluginhost.ErrStart},
		{"alpha", notAProgram, pluginhost.ErrStart},
		{"alpha", broken, ErrBuild},
		{"alpha", filepath.Join(home, "nothing here"), ErrInstall},
	} {
		t.Setenv(behave, tt.which)
		_, _, err := s.Install(t.Context(), tt.source, nil)
		if !errors.Is(err, tt.want) {
			t.Errorf("%s %s: %v", tt.which, tt.source, err)
			continue
		}
		if strings.Contains(err.Error(), ".staging-") && !errors.Is(err, ErrBuild) {
			t.Errorf("the error names the copy: %v", err)
		}
	}
	after, err := os.ReadFile(filepath.Join(filepath.Dir(p.Path()), RecordName))
	if err != nil || string(after) != string(before) {
		t.Errorf("the record changed: %v\n%s", err, after)
	}
	if got := entries(t, home); !slices.Equal(got, list("alpha")) {
		t.Errorf("left behind: %q", got)
	}
	if got := names(t, s); !slices.Equal(got, list("alpha 1.0.0")) {
		t.Errorf("list: %q", got)
	}
}

func TestCollisions(t *testing.T) {
	s, home := newStore(t)
	mustInstall(t, s, "alpha")
	mustInstall(t, s, "gamma")
	for which, want := range map[string]string{
		"builtin-provider":    `vgo keeps the provider name "docker"`,
		"planned-provider":    `vgo keeps the provider name "libvirt"`,
		"taken-provider":      `the plugin "gamma" already provides the provider "gamma-vm"`,
		"builtin-command":     `vgo already has the command "status"`,
		"builtin-alias":       `vgo already has the command "plugins"`,
		"builtin-provisioner": `vgo already has the provisioner "shell"`,
		"builtin-folder":      `vgo already has the synced-folder "rsync"`,
		"taken-command":       `the plugin "alpha" already provides the command "hello"`,
		"taken-provisioner":   `the plugin "alpha" already provides the provisioner "alpha-prov"`,
		"taken-folder":        `the plugin "alpha" already provides the synced-folder "alphafs"`,
	} {
		if _, _, err := install(t, s, which); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", which, err)
		}
	}
	for which, want := range map[string]string{
		"bad-name":    "plugin name",
		"no-name":     "plugin name",
		"bad-command": "command name",
		"bad-type":    "provisioner name",
		"twice":       "there twice",
	} {
		if _, _, err := install(t, s, which); !errors.Is(err, ErrInstall) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", which, err)
		}
	}
	if got := entries(t, home); !slices.Equal(got, list("alpha", "gamma")) {
		t.Errorf("left behind: %q", got)
	}
}

// The record says what a provider can do, so nothing is started to know it.
func TestProviders(t *testing.T) {
	s, home := newStore(t)
	mustInstall(t, s, "alpha")
	mustInstall(t, s, "gamma")
	record, err := os.ReadFile(filepath.Join(home, "plugins", "gamma", RecordName))
	if err != nil || !strings.Contains(string(record), fmt.Sprintf(`"protocol": %d`, pluginproto.Version)) {
		t.Errorf("%v: %s", err, record)
	}
	// Programs that cannot run, to be sure.
	for _, name := range []string{"alpha", "gamma"} {
		programs, err := filepath.Glob(filepath.Join(home, "plugins", name, "vgo-plugin-*"))
		if err != nil || len(programs) != 1 {
			t.Fatal(programs, err)
		}
		// Removed first: it may be a link to this program, which runs.
		if err := errors.Join(os.Remove(programs[0]), os.WriteFile(programs[0], nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	got := s.Providers()
	if len(got) != 1 || got[0].Plugin != "gamma" || got[0].Type != "gamma-vm" || got[0].Snapshots ||
		!slices.Equal(got[0].BoxFormats, list("virtualbox")) {
		t.Errorf("providers %+v", got)
	}
	if _, _, err := s.StartProvider(t.Context(), "gone", nil); !errors.Is(err, ErrNoType) {
		t.Errorf("a provider that no plugin has: %v", err)
	}
}

func TestBrokenRecords(t *testing.T) {
	s, home := newStore(t)
	good := mustInstall(t, s, "alpha")
	record := func(dir, content string) {
		t.Helper()
		path := filepath.Join(home, "plugins", dir)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if content == "" {
			return
		}
		for name, data := range map[string]string{RecordName: content, "prog": "x"} {
			if err := os.WriteFile(filepath.Join(path, name), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	other, err := filepath.Rel(filepath.Join(home, "plugins", "outside"), good.Path())
	if err != nil {
		t.Fatal(err)
	}
	outside, err := json.Marshal(other)
	if err != nil {
		t.Fatal(err)
	}
	record("empty", "")
	record("garbage", "{")
	record("renamed", `{"protocol":2,"name":"alpha","program":"prog"}`)
	record("outside", `{"protocol":2,"name":"outside","program":`+string(outside)+`}`)
	record("noprogram", `{"protocol":2,"name":"noprogram","program":"gone"}`)
	record("old", `{"protocol":0,"name":"old","program":"prog"}`)
	record("badtype", `{"protocol":2,"name":"badtype","program":"prog","provisioners":["A B"]}`)
	record("Upper", `{"protocol":2,"name":"Upper","program":"prog"}`)
	// Not plugins, and nothing to say about them.
	record(".staging-1", "{")
	if err := os.WriteFile(filepath.Join(home, "plugins", "a-file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	plugins, warnings, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(plugins) != 1 || plugins[0].Name != "alpha" {
		t.Errorf("plugins: %+v", plugins)
	}
	if len(warnings) != 8 {
		t.Errorf("%d warnings: %q", len(warnings), warnings)
	}
	for _, w := range warnings {
		if !strings.Contains(w, "is ignored") {
			t.Errorf("warning: %s", w)
		}
	}
	// A broken plugin does not stop an install, and can be removed.
	mustInstall(t, s, "beta")
	if err := s.Uninstall(t.Context(), "garbage"); err != nil {
		t.Error(err)
	}
}

func TestVagrantHomeIsNotWritten(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "setup_version"), []byte("1.5"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(Options{Platform: testPlatform(home), Runner: process.Exec{}})
	if _, _, err := s.List(); !errors.Is(err, state.ErrHomeNotAccessible) {
		t.Errorf("list: %v", err)
	}
	if _, _, err := install(t, s, "alpha"); !errors.Is(err, state.ErrHomeNotAccessible) {
		t.Errorf("install: %v", err)
	}
	if err := s.Uninstall(t.Context(), "alpha"); !errors.Is(err, state.ErrHomeNotAccessible) {
		t.Errorf("uninstall: %v", err)
	}
	found, err := os.ReadDir(home)
	if err != nil || len(found) != 1 {
		t.Errorf("the home was written: %v %v", found, err)
	}
}

// Installs that run at once must leave whole plugins, and never two that provide
// the same thing.
func TestConcurrentInstalls(t *testing.T) {
	s, home := newStore(t)
	const n = 6
	run := func(which string) []error {
		t.Setenv(behave, which)
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				// Linux refuses to run a file while any process has it open for
				// writing, which a child that another goroutine is just starting
				// does for a moment. vgo installs one plugin at a time.
				for {
					_, _, errs[i] = s.Install(t.Context(), os.Args[0], nil)
					if errs[i] == nil || !strings.Contains(errs[i].Error(), "text file busy") {
						return
					}
				}
			})
		}
		wg.Wait()
		return errs
	}

	for _, err := range run("alpha") {
		if err != nil {
			t.Error(err)
		}
	}
	if got := entries(t, home); !slices.Equal(got, list("alpha")) {
		t.Errorf("left behind: %q", got)
	}

	won := 0
	for _, err := range run("racer") {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, ErrConflict):
			t.Error(err)
		}
	}
	if won != 1 || len(names(t, s)) != 2 {
		t.Errorf("%d installs of the command won: %q", won, names(t, s))
	}
}

// A plugin that runs while it is replaced or removed must be left whole or gone
// as a whole.
func TestPluginInUse(t *testing.T) {
	s, home := newStore(t)
	mustInstall(t, s, "alpha")
	_, stop, err := s.Provisioner(t.Context(), "alpha-prov", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := stop(); err != nil {
			t.Error(err)
		}
	}()

	t.Setenv("VGO_TEST_VERSION", "2.0.0")
	_, _, err = install(t, s, "alpha")
	t.Logf("%s: replacing a running plugin: %v", runtime.GOOS, err)
	want := "alpha 2.0.0"
	if err != nil {
		want = "alpha 1.0.0"
	}
	if got := names(t, s); !slices.Equal(got, list(want)) {
		t.Errorf("list: %q, want %s", got, want)
	}

	err = s.Uninstall(t.Context(), "alpha")
	t.Logf("%s: removing a running plugin: %v", runtime.GOOS, err)
	got := names(t, s)
	if (err == nil) != (len(got) == 0) {
		t.Errorf("uninstall said %v and the list is %q; directory: %q", err, got, entries(t, home))
	}
}

func goProject(t *testing.T, mainGo string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{"go.mod": "module example\n\ngo 1.27\n", "main.go": mainGo} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestBuildFailures(t *testing.T) {
	s, home := newStore(t)
	noGo := New(Options{Platform: testPlatform(home), Runner: &processtest.Fake{}})
	if _, _, err := noGo.Install(t.Context(), t.TempDir(), nil); !errors.Is(err, ErrNoGo) {
		t.Errorf("without Go: %v", err)
	}
	if _, err := (process.Exec{}).LookPath("go"); err != nil {
		t.Skip("go is not on PATH")
	}
	for source, want := range map[string]string{
		goProject(t, "package main\n\nfunc main() { nonsense() }\n"): "nonsense",
		goProject(t, "package library\n"):                            "package main",
		t.TempDir():                                                  "go.mod",
	} {
		if _, _, err := s.Install(t.Context(), source, nil); !errors.Is(err, ErrBuild) || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q: %v", want, err)
		}
	}
}

// The lists here are copies: this fails when the configuration learns a type.
func TestBuiltinTypesMatchTheConfiguration(t *testing.T) {
	for file, want := range map[string]struct {
		name string
		list []string
	}{
		"provisioner.go": {"provisionerTypes", builtinProvisioners},
		"folder.go":      {"folderTypes", builtinFolders},
	} {
		parsed, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "config", file), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		var found []string
		ast.Inspect(parsed, func(n ast.Node) bool {
			spec, ok := n.(*ast.ValueSpec)
			if !ok || len(spec.Names) != 1 || spec.Names[0].Name != want.name || len(spec.Values) != 1 {
				return true
			}
			if literal, ok := spec.Values[0].(*ast.CompositeLit); ok {
				for _, e := range literal.Elts {
					if s, ok := e.(*ast.BasicLit); ok {
						value, _ := strconv.Unquote(s.Value)
						found = append(found, value)
					}
				}
			}
			return false
		})
		if !slices.Equal(found, want.list) {
			t.Errorf("config.%s is %q, and here it is %q", want.name, found, want.list)
		}
	}
}

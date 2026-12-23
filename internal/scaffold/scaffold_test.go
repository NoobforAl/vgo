package scaffold_test

import (
	"bytes"
	"context"
	"errors"
	"go/format"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/pluginstore"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/scaffold"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// repository is the checkout that these tests are part of.
func repository(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

var kinds = []pluginstore.Kind{pluginstore.Command, pluginstore.Provisioner, pluginstore.SyncedFolder, pluginstore.Provider}

// goTool runs go in dir and fails the test if it fails.
func goTool(t *testing.T, dir string, args ...string) {
	t.Helper()
	path, err := process.Exec{}.LookPath("go")
	if err != nil {
		t.Skip("go is not on PATH: the projects cannot be built")
	}
	result, err := process.Exec{}.Run(t.Context(), process.Command{Path: path, Args: args, Dir: dir})
	if err != nil || result.ExitCode != 0 {
		t.Fatalf("go %s: status %d, %v\n%s%s", strings.Join(args, " "), result.ExitCode, err,
			result.Stdout, result.Stderr)
	}
}

// machine is an sdk.Machine that records what a plugin does with it.
type machine struct {
	mu  sync.Mutex
	did []string
}

func (m *machine) add(line string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.did = append(m.did, line)
}

func (m *machine) Name() string      { return "web" }
func (m *machine) Provider() string  { return "fake" }
func (m *machine) Output(msg string) { m.add("say " + msg) }

func (m *machine) Execute(_ context.Context, c sdk.GuestCommand) (int, error) {
	m.add("run " + c.Line)
	if c.Stdout != nil {
		answer := "guest\n"
		if c.Line == "mktemp -d" {
			answer = "/tmp/staging\n"
		}
		if _, err := io.WriteString(c.Stdout, answer); err != nil {
			return 0, err
		}
	}
	return 0, nil
}

func (m *machine) Upload(_ context.Context, from, to string) error {
	m.add("copy " + from + " " + to)
	return nil
}

// env is the sdk.Env of a command.
type env struct{ m *machine }

func (e env) Output(msg string)  { e.m.add("out " + msg) }
func (e env) Error(msg string)   { e.m.add("err " + msg) }
func (e env) ProjectDir() string { return "" }
func (e env) Machines(context.Context) ([]sdk.Machine, error) {
	return []sdk.Machine{e.m}, nil
}

// A project made by "plugin create" builds, passes its own tests, installs and
// runs: the criterion of the plugin phase.
func TestCreatedProjectsWork(t *testing.T) {
	store := pluginstore.New(pluginstore.Options{Platform: testPlatform(t.TempDir()), Runner: process.Exec{}})
	for _, kind := range kinds {
		t.Run(string(kind), func(t *testing.T) {
			// A hyphen, which some languages would not allow in a name.
			name := "my-" + string(kind)
			dir := filepath.Join(t.TempDir(), name)
			files, err := scaffold.Create(scaffold.Options{Dir: dir, Name: name, Kind: kind, SDK: repository(t)})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(files, []string{"go.mod", "main.go", "main_test.go", "README.md"}) {
				t.Errorf("files: %q", files)
			}
			for _, file := range []string{"main.go", "main_test.go"} {
				source, err := os.ReadFile(filepath.Join(dir, file))
				if err != nil {
					t.Fatal(err)
				}
				if formatted, err := format.Source(source); err != nil || !bytes.Equal(formatted, source) {
					t.Errorf("%s is not formatted as gofmt does: %v", file, err)
				}
			}
			goTool(t, dir, "mod", "tidy")
			goTool(t, dir, "vet", "./...")
			goTool(t, dir, "test", "./...")

			p, _, err := store.Install(t.Context(), dir, func(line string) { t.Log(line) })
			if err != nil {
				t.Fatal(err)
			}
			if p.Name != name || p.Version != "0.1.0" {
				t.Errorf("installed %q %q", p.Name, p.Version)
			}
			use(t, store, p, kind)
			readmeExample(t, dir, name, kind)
		})
	}
}

// settings is an sdk.ProviderMachine that has only settings.
type settings sdk.Values

func (settings) Name() string                          { return "web" }
func (settings) ID() string                            { return "" }
func (settings) ProjectDir() string                    { return "" }
func (settings) DataDir() string                       { return "" }
func (s settings) Settings() sdk.Values                { return sdk.Values(s) }
func (settings) Box() *sdk.Box                         { return nil }
func (settings) Ports() []sdk.ForwardedPort            { return nil }
func (settings) Output(string)                         {}
func (settings) Created(context.Context, string) error { return errors.New("not expected") }

func use(t *testing.T, store *pluginstore.Store, p pluginstore.Plugin, kind pluginstore.Kind) {
	t.Helper()
	m := &machine{}
	var want []string
	switch kind {
	case pluginstore.Command:
		client, err := store.Start(t.Context(), p, nil)
		if err != nil {
			t.Fatal(err)
		}
		status, err := client.RunCommand(t.Context(), env{m}, p.Name, []string{"-g", "hi"})
		if err != nil || status != 0 {
			t.Fatalf("status %d, %v", status, err)
		}
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}
		want = []string{"run hostname", "say hi from guest"}
	case pluginstore.Provisioner:
		provisioner, stop, err := store.Provisioner(t.Context(), p.Name, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := provisioner.Configure(t.Context(), sdk.Values{"message": "hi"}); err != nil {
			t.Fatal(err)
		}
		if err := provisioner.Provision(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		want = []string{"run echo 'hi'", "say guest"}
	case pluginstore.SyncedFolder:
		folder, stop, err := store.SyncedFolder(t.Context(), p.Name, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := folder.Usable(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		err = folder.Enable(t.Context(), m, []sdk.Folder{{ID: "v", HostPath: "/h", GuestPath: "/g"}})
		if err != nil {
			t.Fatal(err)
		}
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		want = []string{
			"say Copying /h to /g", "run mktemp -d", "copy /h/. /tmp/staging",
			"run chmod 755 '/tmp/staging' && sudo mkdir -p -- '/g' && sudo cp -R -p -- '/tmp/staging/.' '/g'",
			"run sudo rm -rf -- '/tmp/staging'",
		}
	case pluginstore.Provider:
		// Without Docker, which not every computer with these tests has. The
		// integration tests run the machines of this provider.
		provider, stop, err := store.StartProvider(t.Context(), p.Name, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := provider.Check(t.Context(), settings{"image": "x"}); err != nil {
			t.Error(err)
		}
		if err := provider.Check(t.Context(), settings{"imgae": "x"}); err == nil || !strings.Contains(err.Error(), "imgae") {
			t.Errorf("an unknown setting: %v", err)
		}
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		if got := store.Providers(); len(got) != 1 || got[0].Type != p.Name || len(got[0].BoxFormats) != 0 {
			t.Errorf("providers %+v", got)
		}
	}
	if !slices.Equal(m.did, want) {
		t.Errorf("did %q, want %q", m.did, want)
	}
}

// readmeExample loads the Vagrantfile line that the README shows, so that it
// stays one that vgo understands.
func readmeExample(t *testing.T, dir, name string, kind pluginstore.Kind) {
	t.Helper()
	if kind == pluginstore.Command {
		return
	}
	readme, err := os.ReadFile(filepath.Join(dir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, example, found := strings.Cut(string(readme), "```ruby\n")
	example, _, closed := strings.Cut(example, "```")
	if !found || !closed {
		t.Fatalf("no example in the README:\n%s", readme)
	}
	project := t.TempDir()
	vagrantfile := "Vagrant.configure(\"2\") do |config|\n  config.vm.box = \"b\"\n  " + example + "end\n"
	if err := os.WriteFile(filepath.Join(project, "Vagrantfile"), []byte(vagrantfile), 0o600); err != nil {
		t.Fatal(err)
	}
	host := testPlatform(t.TempDir())
	host.Getwd = func() (string, error) { return project, nil }
	loaded, err := load.Load(host, config.PluginTypes{
		Provisioners: []string{name}, SyncedFolders: []string{name}, Providers: []config.PluginProvider{{Name: name}},
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, vagrantfile)
	}
	active := "virtualbox"
	if kind == pluginstore.Provider {
		active = name
	}
	resolved, err := loaded.Resolve(active)
	if err != nil {
		t.Fatal(err)
	}
	vm := resolved.Machines[0].Config.VM
	var got map[string]any
	switch kind {
	case pluginstore.Provisioner:
		for _, p := range vm.Provisioners {
			if p.Type == name {
				got = p.Settings
			}
		}
		if got["message"] != "good morning" {
			t.Errorf("the provisioner is given %v", got)
		}
	case pluginstore.SyncedFolder:
		for _, f := range vm.SyncedFolders {
			if f.Type.V == name {
				got = f.PluginSettings(name)
			}
		}
		if got["owner"] != "vagrant" {
			t.Errorf("the folder is given %v", got)
		}
	case pluginstore.Provider:
		if vm.ProviderSettings["image"] != "my-image-with-sshd" {
			t.Errorf("the provider is given %v", vm.ProviderSettings)
		}
	}
}

func testPlatform(home string) platform.Platform {
	p := platform.Host()
	p.LookupEnv = func(key string) (string, bool) {
		if key == "VGO_HOME" {
			return filepath.Join(home, "home"), true
		}
		return "", false
	}
	return p
}

func TestWithoutSDK(t *testing.T) {
	for _, kind := range kinds {
		dir := t.TempDir() // empty, which is accepted
		if _, err := scaffold.Create(scaffold.Options{Dir: dir, Name: "hello", Kind: kind}); err != nil {
			t.Fatal(err)
		}
		module, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err != nil || string(module) != "module vgo-plugin-hello\n\ngo 1.27\n" {
			t.Errorf("go.mod: %v\n%s", err, module)
		}
		readme, err := os.ReadFile(filepath.Join(dir, "README.md"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(readme), "vgo plugin install .") || strings.Contains(string(readme), "`replace`") {
			t.Errorf("README:\n%s", readme)
		}
	}
}

func TestRefusals(t *testing.T) {
	full := t.TempDir()
	if err := os.WriteFile(filepath.Join(full, "mine"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(full, "mine")
	fresh := filepath.Join(t.TempDir(), "new")
	otherModule := t.TempDir()
	if err := os.WriteFile(filepath.Join(otherModule, "go.mod"), []byte("module other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		o    scaffold.Options
		want error
	}{
		{scaffold.Options{Dir: full, Name: "x", Kind: pluginstore.Command}, scaffold.ErrNotEmpty},
		{scaffold.Options{Dir: file, Name: "x", Kind: pluginstore.Command}, scaffold.ErrNotEmpty},
		{scaffold.Options{Dir: fresh, Name: "Bad", Kind: pluginstore.Command}, scaffold.ErrName},
		{scaffold.Options{Dir: fresh, Name: "../x", Kind: pluginstore.Command}, scaffold.ErrName},
		{scaffold.Options{Dir: fresh, Name: "", Kind: pluginstore.Command}, scaffold.ErrName},
		{scaffold.Options{Dir: fresh, Name: "up", Kind: pluginstore.Command}, scaffold.ErrBuiltin},
		{scaffold.Options{Dir: fresh, Name: "plugins", Kind: pluginstore.Command}, scaffold.ErrBuiltin},
		{scaffold.Options{Dir: fresh, Name: "shell", Kind: pluginstore.Provisioner}, scaffold.ErrBuiltin},
		{scaffold.Options{Dir: fresh, Name: "nfs", Kind: pluginstore.SyncedFolder}, scaffold.ErrBuiltin},
		{scaffold.Options{Dir: fresh, Name: "docker", Kind: pluginstore.Provider}, scaffold.ErrBuiltin},
		{scaffold.Options{Dir: fresh, Name: "parallels", Kind: pluginstore.Provider}, scaffold.ErrBuiltin},
		{scaffold.Options{Dir: fresh, Name: "x", Kind: "guest"}, scaffold.ErrKind},
		{scaffold.Options{Dir: fresh, Name: "x", Kind: pluginstore.Command, SDK: fresh}, scaffold.ErrSDK},
		{scaffold.Options{Dir: fresh, Name: "x", Kind: pluginstore.Command, SDK: otherModule}, scaffold.ErrSDK},
	} {
		if files, err := scaffold.Create(tt.o); !errors.Is(err, tt.want) || files != nil {
			t.Errorf("%+v: %q %v", tt.o, files, err)
		}
	}
	if _, err := os.Stat(fresh); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused create wrote: %v", err)
	}
	if entries, err := os.ReadDir(full); err != nil || len(entries) != 1 {
		t.Errorf("the directory changed: %v %v", entries, err)
	}
	// A name is only taken for what it names: "up" is no provisioner.
	if _, err := scaffold.Create(scaffold.Options{Dir: fresh, Name: "up", Kind: pluginstore.Provisioner}); err != nil {
		t.Error(err)
	}
}

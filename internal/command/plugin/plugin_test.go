package plugincmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/internal/pluginstore"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/scaffold"
	"github.com/NoobforAl/vgo/pkg/sdk"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

func TestMain(m *testing.M) {
	if os.Getenv(pluginproto.CookieEnv) == pluginproto.Cookie {
		sdk.Serve(sdk.Plugin{Name: "toolbox", Version: "1.4.0", Commands: []sdk.Command{tool{}}})
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// tool is the command of the plugin that the test binary is.
type tool struct{}

func (tool) Info() sdk.CommandInfo {
	return sdk.CommandInfo{
		Name:     "tool",
		Synopsis: "does things for tests\nand says no more",
		Flags: []sdk.Flag{
			{Name: "all", Short: "a", Usage: "do all"},
			{Name: "name", Usage: "whom", TakesValue: true},
		},
	}
}

func (tool) Run(ctx context.Context, env sdk.Env, args []string) (int, error) {
	env.Output("args " + strings.Join(args, " "))
	env.Output("dir " + env.ProjectDir())
	fmt.Println("printed by the plugin")
	what := ""
	if len(args) > 0 {
		what = args[0]
	}
	switch what {
	case "fail":
		return 0, errors.New("it did not work")
	case "status":
		env.Error("giving up")
		return 4, nil
	case "machines", "guest":
		machines, err := env.Machines(ctx)
		if err != nil {
			return 1, err
		}
		for _, m := range machines {
			m.Output("I am " + m.Name() + " of " + m.Provider())
			if what != "guest" {
				continue
			}
			var out strings.Builder
			if _, err := m.Execute(ctx, sdk.GuestCommand{Line: "whoami", Stdout: &out}); err != nil {
				return 1, err
			}
			if _, err := io.WriteString(os.Stdout, "got "+out.String()); err != nil {
				return 1, err
			}
			if err := m.Upload(ctx, filepath.Join(env.ProjectDir(), "data"), "there"); err != nil {
				return 1, err
			}
		}
	}
	return 0, nil
}

type fixture struct {
	h     *harness.Harness
	store *pluginstore.Store
	comm  *remote.Communicator
}

func setup(t *testing.T, vagrantfile string) *fixture {
	t.Helper()
	h := harness.New(t, vagrantfile)
	f := &fixture{h: h, comm: &remote.Communicator{}}
	f.store = pluginstore.New(pluginstore.Options{Platform: h.Platform(), Runner: process.Exec{}})
	f.comm.Answer = func(core.GuestCommand) remote.Reply { return remote.Reply{Stdout: "vagrant\n"} }
	return f
}

func (f *fixture) manage(args ...string) (int, error) {
	return f.h.Run(Command(f.h.Registry, f.store), args...)
}

// app is the command table with the plugin commands.
func (f *fixture) app(t *testing.T) (*cli.App, []string) {
	t.Helper()
	app := cli.NewApp()
	return app, Register(app, f.store, f.h.Registry, remote.Connect(f.comm), remote.Detect(&remote.Guest{}))
}

// run runs a plugin command as the command table does.
func (f *fixture) run(t *testing.T, args ...string) (int, error) {
	t.Helper()
	plugins, _, err := f.store.List()
	if err != nil || len(plugins) != 1 {
		t.Fatal(plugins, err)
	}
	r := runner{store: f.store, registry: f.h.Registry, connect: remote.Connect(f.comm), detect: remote.Detect(&remote.Guest{})}
	return f.h.Run(r.command(plugins[0], plugins[0].Commands[0]), args...)
}

func (f *fixture) install(t *testing.T) {
	t.Helper()
	if code, err := f.manage("install", os.Args[0]); err != nil || code != 0 {
		t.Fatalf("install: %d %v", code, err)
	}
}

func TestManage(t *testing.T) {
	f := setup(t, "")
	if code, err := f.manage("list"); err != nil || code != 0 {
		t.Fatal(code, err)
	}
	f.h.Expect("Built-in providers: fake", "No plugins installed.")

	f.install(t)
	f.h.Expect("runs on this computer with the rights of your", "Installed the plugin 'toolbox (1.4.0)'!",
		"command: tool")
	// The warning about rights comes before the program is run.
	said := f.h.UI.Text()
	if strings.Index(said, "rights") > strings.Index(said, "Installing the plugin") {
		t.Errorf("order:\n%s", said)
	}
	f.install(t)
	f.h.Expect("It replaces the one that was installed.")

	if code, err := f.manage("list"); err != nil || code != 0 {
		t.Fatal(code, err)
	}
	f.h.Expect("Installed plugins:", "toolbox (1.4.0)\n  - command: tool")
	machine := f.h.UI.Text("machine")
	want := "builtin-provider,fake\nplugin-name,toolbox\nplugin-version,1.4.0\nplugin-command,tool"
	if machine != want {
		t.Errorf("machine records:\n%s", machine)
	}
	for _, m := range f.h.UI.Messages() {
		if strings.HasPrefix(m.Text, "plugin-version,") && m.Target != "toolbox" {
			t.Errorf("the version record is about %q", m.Target)
		}
	}

	if code, err := f.manage("uninstall", "toolbox"); err != nil || code != 0 {
		t.Fatal(code, err)
	}
	f.h.Expect("Uninstalling the 'toolbox' plugin...", "Uninstalled the plugin 'toolbox'.")
	if _, err := f.manage("uninstall", "toolbox"); !errors.Is(err, pluginstore.ErrNotInstalled) {
		t.Errorf("uninstall again: %v", err)
	}
}

func TestListWarnsOfBrokenPlugins(t *testing.T) {
	f := setup(t, "")
	f.h.Write("home/plugins/broken/vgo-plugin.json", "{")
	f.h.Write("home/vgo-state.json", "{}")
	if code, err := f.manage("list"); err != nil || code != 0 {
		t.Fatal(code, err)
	}
	if warned := f.h.UI.Text("warn"); !strings.Contains(warned, "broken") {
		t.Errorf("warnings: %q", warned)
	}
}

func TestUsage(t *testing.T) {
	f := setup(t, "")
	for _, args := range [][]string{{"-h"}, {"list", "-h"}, {"install", "--help"}, {"create", "-h"}, {"uninstall", "-h"}} {
		if code, err := f.manage(args...); err != nil || code != 0 {
			t.Errorf("%q: %d %v", args, code, err)
		}
		f.h.Expect("Usage: vgo plugin")
	}
	for _, args := range [][]string{
		nil, {"nonsense"}, {"list", "x"}, {"install"}, {"install", "a", "b"}, {"install", ""},
		{"uninstall"}, {"create"}, {"create", "x"},
	} {
		if code, err := f.manage(args...); code != 1 || !errors.Is(err, project.ErrInvalidUsage) {
			t.Errorf("%q: %d %v", args, code, err)
		}
	}
	for _, args := range [][]string{{"--bogus", "list"}, {"list", "--bogus"}} {
		if code, err := f.manage(args...); code != 1 || !errors.Is(err, cli.ErrInvalidOptions) {
			t.Errorf("%q: %d %v", args, code, err)
		}
	}
	// Nothing was written for any of them.
	if _, err := os.Stat(filepath.Join(f.h.Root, "home")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the home was written: %v", err)
	}
}

func TestCreate(t *testing.T) {
	f := setup(t, "")
	if code, err := f.manage("create", "hello", "--type", "provisioner"); err != nil || code != 0 {
		t.Fatal(code, err)
	}
	f.h.Expect("Next steps:\n\n  cd hello\n  go mod tidy\n  go test ./...\n  vgo plugin install .\n",
		`"go mod tidy" fetches github.com/NoobforAl/vgo`)
	if _, err := os.Stat(filepath.Join(f.h.Root, "hello", "main.go")); err != nil {
		t.Error(err)
	}
	if _, err := f.manage("create", "hello", "--type", "provisioner"); !errors.Is(err, scaffold.ErrNotEmpty) {
		t.Errorf("again: %v", err)
	}

	// A relative --sdk is relative to the working directory of the command.
	checkout, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if code, err := f.manage("create", "local", "--type=command", "--sdk", checkout); err != nil || code != 0 {
		t.Fatal(code, err)
	}
	if strings.Contains(f.h.UI.Text(), "fetches") {
		t.Errorf("with --sdk nothing is fetched:\n%s", f.h.UI.Text())
	}
	module, err := os.ReadFile(filepath.Join(f.h.Root, "local", "go.mod"))
	if err != nil || !strings.Contains(string(module), "replace github.com/NoobforAl/vgo => ") {
		t.Errorf("go.mod: %v\n%s", err, module)
	}

	for _, tt := range []struct {
		args []string
		want error
	}{
		{[]string{"create", "../up", "--type", "command"}, scaffold.ErrName},
		{[]string{"create", "up", "--type", "command"}, scaffold.ErrBuiltin},
		{[]string{"create", "x", "--type", "guest"}, scaffold.ErrKind},
		{[]string{"create", "libvirt", "--type", "provider"}, scaffold.ErrBuiltin},
		{[]string{"create", "x", "--type", "command", "--sdk", ""}, scaffold.ErrSDK},
		{[]string{"create", "x", "--type", "command", "--sdk", "nowhere"}, scaffold.ErrSDK},
	} {
		if _, err := f.manage(tt.args...); !errors.Is(err, tt.want) {
			t.Errorf("%q: %v", tt.args, err)
		}
	}
}

func TestPluginCommandHelpStartsNothing(t *testing.T) {
	f := setup(t, "")
	f.install(t)
	// A plugin that cannot be started any more still has its help.
	plugins, _, err := f.store.List()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plugins[0].Path(), []byte("broken"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-h"}, {"x", "--help"}} {
		if code, err := f.run(t, args...); err != nil || code != 0 {
			t.Fatal(code, err)
		}
		want := "Usage: vgo tool [<args>]\n\ndoes things for tests\n\nOptions:\n\n" +
			"    -a, --all            do all\n" +
			"        --name <value>   whom\n\n" +
			`This command comes from the plugin "toolbox" 1.4.0`
		if got := f.h.UI.Text(); got != want {
			t.Errorf("help:\n%q\nwant:\n%q", got, want)
		}
	}
	// After "--", -h is for the plugin, which now has to start and cannot.
	if code, err := f.run(t, "--", "-h"); code != 1 || err == nil || !strings.Contains(err.Error(), `plugin "toolbox"`) {
		t.Errorf("%d %v", code, err)
	}
}

func TestRunPluginCommand(t *testing.T) {
	f := setup(t, harness.Multi)
	f.h.Write("data", "content")
	f.install(t)

	// The arguments arrive as they were typed.
	if code, err := f.run(t, "--all", "--name=x", "--", "-h"); err != nil || code != 0 {
		t.Fatal(code, err)
	}
	f.h.Expect("args --all --name=x -- -h", "dir "+f.h.Root)
	if said := f.h.UI.Text("error"); said != "printed by the plugin" {
		t.Errorf("standard error of the plugin: %q", said)
	}
	if code, err := f.run(t, "status"); err != nil || code != 4 {
		t.Errorf("status: %d %v", code, err)
	}
	f.h.Expect("giving up")
	if code, err := f.run(t, "fail"); code != 1 || err == nil || err.Error() != `plugin "toolbox": it did not work` {
		t.Errorf("fail: %d %v", code, err)
	}

	// Listing the machines connects to none of them.
	if code, err := f.run(t, "machines"); err != nil || code != 0 {
		t.Fatal(code, err)
	}
	f.h.Expect("I am web1 of fake", "I am db of fake", "I am web2 of fake")
	targets := []string{}
	for _, m := range f.h.UI.Messages() {
		if strings.HasPrefix(m.Text, "I am ") {
			targets = append(targets, m.Target)
		}
	}
	if !slices.Equal(targets, []string{"web1", "db", "web2"}) || len(f.comm.Events()) != 0 {
		t.Errorf("targets %q, events %q", targets, f.comm.Events())
	}

	// A machine that is not up gives the error every command gives.
	_, err := f.run(t, "guest")
	if !errors.Is(err, project.ErrVMNotCreated) || apperr.Class(err) != "Vagrant::Errors::VMNotCreatedError" {
		t.Errorf("not created: %v", err)
	}

	f.h.OK(up.Command(f.h.Registry))
	for _, id := range f.h.World.Machines() {
		if id != project.Running {
			t.Fatalf("machines: %v", f.h.World.Machines())
		}
	}
	// web2 is left out by "up".
	_, err = f.run(t, "guest")
	if !errors.Is(err, project.ErrVMNotCreated) {
		t.Errorf("web2: %v", err)
	}
	f.h.OK(up.Command(f.h.Registry), "web2")
	before := len(f.comm.Events())
	if code, err := f.run(t, "guest"); err != nil || code != 0 {
		t.Fatal(code, err, f.h.UI.Text())
	}
	uploads := f.comm.Uploads()
	if len(uploads) < 3 || uploads[len(uploads)-1].From != filepath.Join(f.h.Root, "data") || uploads[len(uploads)-1].To != "there" {
		t.Errorf("uploads: %+v", uploads)
	}
	closed := 0
	for _, e := range f.comm.Events()[before:] {
		if e == "close" {
			closed++
		}
	}
	if closed != 3 {
		t.Errorf("%d connections closed: %q", closed, f.comm.Events()[before:])
	}
	f.h.Expect("got vagrant")

	for id := range f.h.World.Machines() {
		f.h.World.Set(id, "poweroff")
	}
	if _, err = f.run(t, "guest"); !errors.Is(err, project.ErrVMNotRunning) {
		t.Errorf("halted: %v", err)
	}
}

func TestRunPluginCommandOutsideAProject(t *testing.T) {
	f := setup(t, "")
	f.install(t)
	if code, err := f.run(t); err != nil || code != 0 {
		t.Fatal(code, err)
	}
	if !strings.Contains(f.h.UI.Text()+"\n", "\ndir \n") {
		t.Errorf("output: %q", f.h.UI.Text())
	}
	if _, err := f.run(t, "machines"); !errors.Is(err, load.ErrNoEnvironment) {
		t.Errorf("machines: %v", err)
	}
}

func TestRegister(t *testing.T) {
	f := setup(t, "")
	f.install(t)
	// A record from a vgo that had no "up" yet must not replace it now.
	f.h.Write("home/plugins/old/prog", "x")
	f.h.Write("home/plugins/old/vgo-plugin.json",
		`{"protocol":2,"name":"old","program":"prog","commands":[{"name":"up"},{"name":"later"}]}`)
	f.h.Write("home/plugins/broken/vgo-plugin.json", "{")

	app, warnings := f.app(t)
	if len(warnings) != 2 || !strings.Contains(strings.Join(warnings, "\n"), `"up"`) {
		t.Errorf("warnings: %q", warnings)
	}
	for _, name := range []string{"tool", "later"} {
		if app.Add(cli.Command{Name: name}) {
			t.Errorf("%q was not registered", name)
		}
	}
}

func TestRegisterWithAHomeThatCannotBeRead(t *testing.T) {
	f := setup(t, "")
	f.h.Write("home/setup_version", "1.5")
	app, warnings := f.app(t)
	if len(warnings) != 1 || !app.Add(cli.Command{Name: "tool"}) {
		t.Errorf("warnings: %q", warnings)
	}
}

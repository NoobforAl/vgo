// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process/processtest"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// testPlatform has its own home directory and only the given variables.
func testPlatform(goos, home string, env map[string]string) platform.Platform {
	return platform.Platform{
		OS: goos,
		LookupEnv: func(key string) (string, bool) {
			v, ok := env[key]
			return v, ok
		},
		UserHomeDir: func() (string, error) { return home, nil },
	}
}

func testInvocation(t *testing.T) (Invocation, *uitest.Recorder) {
	t.Helper()
	rec := &uitest.Recorder{}
	return Invocation{
		UI:       rec,
		Platform: testPlatform("linux", t.TempDir(), nil),
		Runner:   &processtest.Fake{},
		Version:  "1.2.3",
	}, rec
}

// run does what main does with a command line.
func run(ctx context.Context, t *testing.T, app *App, inv Invocation, args ...string) int {
	t.Helper()
	g, rest, err := ParseGlobal(args)
	if err != nil {
		t.Fatal(err)
	}
	return app.Run(ctx, g, rest, inv)
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	got += "\n"
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if w := strings.ReplaceAll(string(want), "\r\n", "\n"); got != w {
		t.Errorf("%s differs.\ngot:\n%s\nwant:\n%s", path, got, w)
	}
}

// panicked is what runMissing returns when the program ended with the panic of a
// feature that is not implemented.
const panicked = -1

func runMissing(t *testing.T, app *App, inv Invocation, args ...string) (status int) {
	t.Helper()
	defer func() {
		switch v := recover(); v.(type) {
		case nil:
		case notImplemented:
			status = panicked
		default:
			panic(v)
		}
	}()
	return run(context.Background(), t, app, inv, args...)
}

func TestNotImplementedPanics(t *testing.T) {
	missing := apperr.New("config_invalid", "secret text")
	missing.NotImplemented = true
	for _, tt := range []struct {
		name string
		err  error
		want int
	}{
		{"by code", fmt.Errorf("up: %w", errNotImplemented), panicked},
		{"one of several", errors.Join(errors.New("x"), errNotImplemented), panicked},
		{"a bad configuration that needs it", missing, panicked},
		{"another error", apperr.New(apperr.CodeUnsupported, "no"), 1},
	} {
		inv, rec := testInvocation(t)
		app := NewApp(Command{Name: "up", Run: func(context.Context, *Invocation) (int, error) { return 1, tt.err }})
		if got := runMissing(t, app, inv, "up"); got != tt.want {
			t.Errorf("%s: status %d, want %d", tt.name, got, tt.want)
		}
		if !strings.Contains(rec.Text(), tt.err.Error()) {
			t.Errorf("%s: the message was not shown: %q", tt.name, rec.Text())
		}
	}
	if text := (notImplemented{}).Error(); strings.Contains(text, "secret") {
		t.Errorf("the panic repeats the error: %s", text)
	}
}

func TestGolden(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		status int
	}{
		{name: "help", args: []string{"--help"}},
		{name: "list-commands", args: []string{"list-commands"}},
		{name: "list-commands-help", args: []string{"help", "list-commands"}},
		{name: "version", args: []string{"version"}},
		{name: "version-help", args: []string{"version", "-h"}},
		{name: "unimplemented-help", args: []string{"help", "up"}},
		{name: "unsupported-help", args: []string{"cloud", "auth", "--help"}},
		{name: "login-help", args: []string{"login", "-h"}},
		{name: "unimplemented", args: []string{"box", "add", "--force", "x"}, status: panicked},
		{name: "unsupported", args: []string{"login"}, status: panicked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv, rec := testInvocation(t)
			if status := runMissing(t, NewApp(), inv, tt.args...); status != tt.status {
				t.Errorf("status = %d, want %d", status, tt.status)
			}
			golden(t, tt.name, rec.Text())
		})
	}
}

func TestHelpRoutes(t *testing.T) {
	app := NewApp()
	top := app.usage()
	tests := []struct {
		args   []string
		status int
	}{
		{args: nil, status: 1},
		{args: []string{"-h"}},
		{args: []string{"--help", "up"}},
		{args: []string{"help"}, status: 1}, // as Vagrant does
		{args: []string{"help", "-h"}},
		{args: []string{"help", "help"}},
		{args: []string{"help", "nonsense"}, status: 1},
		{args: []string{"nonsense"}, status: 1},
		{args: []string{"nonsense", "-h"}, status: 1},
	}
	for _, tt := range tests {
		inv, rec := testInvocation(t)
		if status := run(context.Background(), t, app, inv, tt.args...); status != tt.status {
			t.Errorf("%q: status = %d, want %d", tt.args, status, tt.status)
		}
		if got := rec.Text(); got != top {
			t.Errorf("%q: got\n%s\nwant the top-level help", tt.args, got)
		}
		if got := rec.Text("machine"); !strings.Contains(got, "cli-command,up\n") || strings.Contains(got, "cli-command,cap") {
			t.Errorf("%q: machine records = %q, want the primary commands", tt.args, got)
		}
	}
}

func TestCommandTable(t *testing.T) {
	vagrant := strings.Fields(`autocomplete box cap cloud destroy docker-exec docker-logs docker-run
		global-status halt help init list-commands login package plugin port powershell provider
		provision push rdp reload resume rsync rsync-auto snapshot ssh ssh-config status suspend up
		upload validate version winrm winrm-config`)
	if len(vagrant) != 37 {
		t.Fatalf("%d Vagrant commands, want 37", len(vagrant))
	}
	want := slices.Sorted(slices.Values(append(vagrant, "doctor", "download", "install", "verify")))

	app := NewApp()
	if got := app.names(); !slices.Equal(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	for _, name := range want {
		c := app.commands[name]
		if c.Run != nil {
			continue
		}
		if (c.Phase > 0) == (c.Unsupported != "") {
			t.Errorf("%s: needs exactly one of Phase and Unsupported", name)
		}
		// Nothing that does nothing may succeed, whatever it is given.
		for _, args := range [][]string{{name}, {name, "sub", "--flag"}, {name, "--", "-h"}} {
			inv, rec := testInvocation(t)
			if status := runMissing(t, app, inv, args...); status != panicked {
				t.Errorf("%q: status = %d, want a panic", args, status)
			}
			const class = "VGo::Errors::not_implemented"
			if got := rec.Text("machine"); !strings.HasPrefix(got, "error-exit,"+class+",") {
				t.Errorf("%q: machine = %q, want error-exit %s", args, got, class)
			}
			if rec.Text("error") == "" {
				t.Errorf("%q: no error shown", args)
			}
		}
	}
}

func TestExtraCommands(t *testing.T) {
	var got []string
	record := func(_ context.Context, inv *Invocation) (int, error) {
		got = inv.Args
		return 0, nil
	}
	app := NewApp(
		Command{Name: "doctor", Synopsis: "replaced", Primary: true, Run: record},
		Command{Name: "plugin", Run: record},
		Command{Name: "extra", Aliases: []string{"x"}, Run: record},
	)
	for _, name := range []string{"doctor", "plugin", "plugins", "extra", "x"} {
		got = nil
		inv, _ := testInvocation(t)
		if status := run(context.Background(), t, app, inv, "--debug", name, "a", "--", "--debug"); status != 0 {
			t.Errorf("%s: status = %d", name, status)
		}
		if want := []string{"a", "--", "--debug"}; !slices.Equal(got, want) {
			t.Errorf("%s: args = %q, want %q", name, got, want)
		}
	}
	if len(app.names()) != len(NewApp().names())+1 {
		t.Errorf("commands = %q, want one added", app.names())
	}
}

func TestAddNeverReplaces(t *testing.T) {
	ran := ""
	command := func(name string, aliases ...string) Command {
		return Command{Name: name, Aliases: aliases, Run: func(context.Context, *Invocation) (int, error) {
			ran = name
			return 0, nil
		}}
	}
	app := NewApp()
	before := len(app.names())
	// A built-in name, a built-in alias, and an alias that takes one of the two.
	for _, c := range []Command{
		command("up"), command("version"), command("plugins"),
		command("mine", "status"), command("other", "plugins"),
	} {
		if app.Add(c) {
			t.Errorf("%q with aliases %q was added", c.Name, c.Aliases)
		}
	}
	if !app.Add(command("hello", "hi")) {
		t.Fatal("a new command was not added")
	}
	if app.Add(command("hello")) || app.Add(command("hi")) {
		t.Error("an added command or its alias was replaced")
	}
	if len(app.names()) != before+1 {
		t.Errorf("commands = %q, want one added", app.names())
	}
	inv, _ := testInvocation(t)
	if status := run(context.Background(), t, app, inv, "hi"); status != 0 || ran != "hello" {
		t.Errorf("status %d, ran %q", status, ran)
	}
	for name, want := range map[string]bool{"up": true, "plugins": true, "hello": false, "": false} {
		if IsBuiltin(name) != want {
			t.Errorf("IsBuiltin(%q) = %v", name, !want)
		}
	}
}

func TestExitCodes(t *testing.T) {
	custom := apperr.New("custom", "custom failure")
	custom.Exit = 7
	tests := []struct {
		name    string
		args    []string
		status  int
		err     error
		want    int
		machine string
	}{
		{name: "success", args: []string{"x"}},
		{name: "status without error", args: []string{"x"}, status: 3, want: 3},
		{name: "plain error", args: []string{"x"}, err: errors.New("boom"), want: 1,
			machine: "error-exit,VGo::Errors::internal,boom"},
		{name: "error with exit code", args: []string{"x"}, err: custom, want: 7,
			machine: "error-exit,VGo::Errors::custom,custom failure"},
		{name: "invalid option", args: []string{"version", "--bogus"}, want: 1,
			machine: "error-exit,Vagrant::Errors::CLIInvalidOptions,"},
		{name: "invalid option before command", args: []string{"--bogus", "x"}, want: 1,
			machine: "error-exit,Vagrant::Errors::CLIInvalidOptions,"},
		{name: "version flag", args: []string{"x", "--version"}, status: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := NewApp(Command{Name: "x", Run: func(context.Context, *Invocation) (int, error) {
				return tt.status, tt.err
			}})
			inv, rec := testInvocation(t)
			if status := run(context.Background(), t, app, inv, tt.args...); status != tt.want {
				t.Errorf("status = %d, want %d", status, tt.want)
			}
			if got := rec.Text("machine"); !strings.HasPrefix(got, tt.machine) || (tt.machine == "" && got != "") {
				t.Errorf("machine = %q, want %q", got, tt.machine)
			}
		})
	}
}

func TestVersionFlag(t *testing.T) {
	for _, args := range [][]string{{"-v"}, {"up", "--version"}, {"-h", "-v"}} {
		inv, rec := testInvocation(t)
		if status := run(context.Background(), t, NewApp(), inv, args...); status != 0 {
			t.Errorf("%q: status = %d, want 0", args, status)
		}
		if got := rec.Text(); got != "vgo 1.2.3" {
			t.Errorf("%q: output = %q", args, got)
		}
	}
}

func TestInterrupt(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		cancel bool // before Run rather than inside the command
		err    func(context.Context) error
		errors int
	}{
		{name: "before start", args: []string{"x"}, cancel: true},
		{name: "command succeeds", args: []string{"x"}, err: func(context.Context) error { return nil }},
		{name: "command returns the context error", args: []string{"x"},
			err: func(ctx context.Context) error { return ctx.Err() }},
		{name: "another error is still shown", args: []string{"x"}, errors: 1,
			err: func(context.Context) error { return errors.New("rollback failed") }},
		{name: "through help", args: []string{"help", "x"}, err: func(ctx context.Context) error { return ctx.Err() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			app := NewApp(Command{Name: "x", Run: func(ctx context.Context, _ *Invocation) (int, error) {
				if tt.cancel {
					t.Error("command ran after cancellation")
				}
				cancel()
				return 0, tt.err(ctx)
			}})
			if tt.cancel {
				cancel()
			}
			inv, rec := testInvocation(t)
			if status := run(ctx, t, app, inv, tt.args...); status != 1 {
				t.Errorf("status = %d, want 1", status)
			}
			if got := rec.Text("info"); got != interruptMessage {
				t.Errorf("info = %q, want one interrupt message", got)
			}
			if got := len(strings.Fields(rec.Text("error"))); (got > 0) != (tt.errors > 0) {
				t.Errorf("errors = %q", rec.Text("error"))
			}
		})
	}
}

func TestCommandsListsAddedOnes(t *testing.T) {
	app := NewApp()
	if !app.Add(Command{Name: "zz-plugin", Aliases: []string{"zz"}}) {
		t.Fatal("not added")
	}
	got := app.Commands()
	names := make([]string, len(got))
	for i, c := range got {
		names[i] = c.Name
	}
	if !slices.IsSorted(names) || !slices.Contains(names, "zz-plugin") || !slices.Contains(names, "box") {
		t.Errorf("Commands() = %q", names)
	}
}

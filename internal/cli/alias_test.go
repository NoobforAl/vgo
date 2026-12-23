// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/process/processtest"
)

func TestParseAliases(t *testing.T) {
	tests := []struct {
		name    string
		data    string
		want    map[string]string
		invalid bool
	}{
		{name: "empty", want: map[string]string{}},
		{name: "simple", data: "st=status", want: map[string]string{"st": "status"}},
		{
			name: "whitespace, comments, CRLF and BOM",
			data: "\ufeff# one\r\n   # two = x\r\n\r\n   st   =   status --x   \r\nkey! = up",
			want: map[string]string{"st": "status --x", "key!": "up"},
		},
		{name: "equals in command", data: "k = a = b", want: map[string]string{"k": "a = b"}},
		{name: "no value", data: "a\nb =\n= c\n", want: map[string]string{}},
		{name: "last wins", data: "a=1\na=2", want: map[string]string{"a": "2"}},
		{name: "space in keyword", data: "a b = c", invalid: true},
		{name: "tab in keyword", data: "a\tb = c", invalid: true},
		{name: "space without value", data: "a b", invalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseAliases(tt.data)
			if errors.Is(err, errAliasInvalid) != tt.invalid || (err != nil) != tt.invalid {
				t.Fatalf("error = %v, want invalid %v", err, tt.invalid)
			}
			if !maps.Equal(got, tt.want) {
				t.Errorf("aliases = %q, want %q", got, tt.want)
			}
		})
	}
}

const testAliases = `
st = status-probe --fast
two = st again
up = status-probe shadowed
plugins = status-probe shadowed
self = self
ping = pong
pong = ping -x
viahelp = help viahelp
boot = up
sh = !echo hi
helped = help
`

func TestAliases(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		status int
		got    []string // arguments the probe command received
		shell  string   // command line given to the runner
		text   string   // part of what was shown
	}{
		{name: "expanded with arguments", args: []string{"st", "web", "--", "-v"}, got: []string{"--fast", "web", "--", "-v"}},
		{name: "alias of alias", args: []string{"two", "web"}, got: []string{"--fast", "again", "web"}},
		{name: "built-in wins", args: []string{"up"}, status: panicked, text: "`vgo up` command is not implemented"},
		{name: "command alias wins", args: []string{"plugins"}, status: panicked, text: "`vgo plugin` command is not implemented"},
		{name: "to an unimplemented command", args: []string{"boot"}, status: panicked, text: "phase 5"},
		{name: "help of an alias", args: []string{"help", "st"}, got: []string{"--fast", "-h"}},
		{name: "alias to help", args: []string{"helped", "version"}, text: "Usage: vgo version"},
		{name: "refers to itself", args: []string{"self"}, status: 1, text: "runs itself"},
		{name: "cycle", args: []string{"ping"}, status: 1, text: "runs itself"},
		{name: "cycle through help", args: []string{"viahelp"}, status: 1, text: "runs itself"},
		{name: "shell", args: []string{"sh", "a b", "-x"}, status: 5, shell: "sh -c echo hi a b -x"},
		{name: "help of a shell alias does not run it", args: []string{"help", "sh"}, text: "alias for: !echo hi"},
	}
	file := filepath.Join(t.TempDir(), "my-aliases")
	if err := os.WriteFile(file, []byte(testAliases), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			app := NewApp(Command{Name: "status-probe", Run: func(_ context.Context, inv *Invocation) (int, error) {
				got = inv.Args
				return 0, nil
			}})
			fake := &processtest.Fake{Responses: map[string]processtest.Response{}}
			if tt.shell != "" {
				fake.Responses[tt.shell] = processtest.Response{ExitCode: tt.status}
			}
			inv, rec := testInvocation(t)
			inv.Runner = fake
			inv.Platform = testPlatform("linux", t.TempDir(), map[string]string{"VAGRANT_ALIAS_FILE": file})

			if status := runMissing(t, app, inv, tt.args...); status != tt.status {
				t.Errorf("status = %d, want %d (%s)", status, tt.status, rec.Text())
			}
			if !slices.Equal(got, tt.got) {
				t.Errorf("args = %q, want %q", got, tt.got)
			}
			if !strings.Contains(rec.Text(), tt.text) {
				t.Errorf("text = %q, want it to contain %q", rec.Text(), tt.text)
			}
			if calls := fake.Calls(); (len(calls) == 1) != (tt.shell != "") {
				t.Errorf("runner calls = %v", calls)
			}
		})
	}
}

func TestAliasFileLocation(t *testing.T) {
	user, home := t.TempDir(), t.TempDir()
	for dir, data := range map[string]string{filepath.Join(user, ".vgo.d"): "v = version", home: "h = version"} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "aliases"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name   string
		env    map[string]string
		alias  string
		status int
	}{
		{name: "default home", alias: "v"},
		{name: "VGO_HOME", env: map[string]string{"VGO_HOME": home}, alias: "h"},
		{name: "missing file", env: map[string]string{"VAGRANT_ALIAS_FILE": filepath.Join(home, "no")}, alias: "v", status: 1},
		{name: "directory", env: map[string]string{"VAGRANT_ALIAS_FILE": home}, alias: "v", status: 1},
	}
	for _, tt := range tests {
		inv, rec := testInvocation(t)
		inv.Platform = testPlatform("linux", user, tt.env)
		if status := run(context.Background(), t, NewApp(), inv, tt.alias); status != tt.status {
			t.Errorf("%s: status = %d, want %d (%s)", tt.name, status, tt.status, rec.Text("error"))
		}
	}
}

func TestInvalidAliasFile(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "aliases"), []byte("a b = c"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"a"}, {"help", "a"}} {
		inv, rec := testInvocation(t)
		inv.Platform = testPlatform("linux", t.TempDir(), map[string]string{"VGO_HOME": home})
		if status := run(context.Background(), t, NewApp(), inv, args...); status != 1 {
			t.Errorf("%q: status = %d, want 1", args, status)
		}
		if got := rec.Text("machine"); !strings.HasPrefix(got, "error-exit,Vagrant::Errors::AliasInvalidError,") {
			t.Errorf("%q: machine = %q", args, got)
		}
	}
	// Built-in commands do not read the file.
	inv, _ := testInvocation(t)
	inv.Platform = testPlatform("linux", t.TempDir(), map[string]string{"VGO_HOME": home})
	if status := run(context.Background(), t, NewApp(), inv, "version"); status != 0 {
		t.Errorf("version: status = %d, want 0", status)
	}
}

func TestShellAliasCommand(t *testing.T) {
	file := filepath.Join(t.TempDir(), "aliases")
	if err := os.WriteFile(file, []byte("plain = !echo hi\nquoted = !echo \"hi\""), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		os, alias, line string
		env             []string
	}{
		{os: "linux", alias: "quoted", line: `sh -c echo "hi"`, env: []string{"VGO_ALIAS_STACK=outer quoted"}},
		{os: "windows", alias: "plain", line: `cmd /C echo hi`, env: []string{"VGO_ALIAS_STACK=outer plain"}},
		{os: "windows", alias: "quoted", line: `cmd /C %VGO_ALIAS_LINE%`,
			env: []string{"VGO_ALIAS_STACK=outer quoted", `VGO_ALIAS_LINE=echo "hi"`}},
	}
	for _, tt := range tests {
		fake := &processtest.Fake{Responses: map[string]processtest.Response{tt.line: {Stdout: "out", Stderr: "err"}}}
		var stdout, stderr bytes.Buffer
		inv, rec := testInvocation(t)
		inv.Runner, inv.Stdin, inv.Stdout, inv.Stderr = fake, strings.NewReader(""), &stdout, &stderr
		inv.Platform = testPlatform(tt.os, t.TempDir(),
			map[string]string{"VAGRANT_ALIAS_FILE": file, "VGO_ALIAS_STACK": "outer"})

		if status := run(context.Background(), t, NewApp(), inv, tt.alias); status != 0 {
			t.Fatalf("%s %s: status = %d (%s)", tt.os, tt.alias, status, rec.Text("error"))
		}
		c := fake.Calls()[0]
		if !slices.Equal(c.Env, tt.env) {
			t.Errorf("%s %s: env = %q, want %q", tt.os, tt.alias, c.Env, tt.env)
		}
		if c.Stdin != inv.Stdin || stdout.String() != "out" || stderr.String() != "err" {
			t.Errorf("%s %s: the terminal streams were not passed on", tt.os, tt.alias)
		}
	}

	// A shell alias that is already running is refused.
	inv, rec := testInvocation(t)
	inv.Platform = testPlatform("linux", t.TempDir(),
		map[string]string{"VAGRANT_ALIAS_FILE": file, "VGO_ALIAS_STACK": "plain"})
	if status := run(context.Background(), t, NewApp(), inv, "plain"); status != 1 ||
		!strings.Contains(rec.Text("error"), "runs itself") {
		t.Errorf("recursion: status = %d, error = %q", status, rec.Text("error"))
	}
}

// TestShellAliasOnHost runs the real shell of this machine.
func TestShellAliasOnHost(t *testing.T) {
	file := filepath.Join(t.TempDir(), "aliases")
	data := "say = !echo \"a  &  b\"\nfail = !exit 3"
	if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	want := "a  &  b"
	if runtime.GOOS == "windows" {
		want = `"a  &  b"` // cmd's echo keeps the quotes
	}
	tests := []struct {
		alias  string
		status int
		out    string
	}{
		{alias: "say", out: want},
		{alias: "fail", status: 3},
	}
	for _, tt := range tests {
		var stdout, stderr bytes.Buffer
		inv, rec := testInvocation(t)
		inv.Runner, inv.Stdout, inv.Stderr = process.Exec{}, &stdout, &stderr
		inv.Platform = testPlatform(runtime.GOOS, t.TempDir(), map[string]string{"VAGRANT_ALIAS_FILE": file})

		if status := run(context.Background(), t, NewApp(), inv, tt.alias); status != tt.status {
			t.Errorf("%s: status = %d, want %d (%s%s)", tt.alias, status, tt.status, rec.Text("error"), stderr.String())
		}
		if got := strings.TrimSpace(stdout.String()); got != tt.out {
			t.Errorf("%s: output = %q, want %q", tt.alias, got, tt.out)
		}
	}
}

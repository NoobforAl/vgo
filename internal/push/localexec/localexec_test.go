package localexec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/process/processtest"
	"github.com/NoobforAl/vgo/internal/push"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

// recorder runs nothing. It keeps the command and what its script held, since a
// temporary script is gone once Run returns.
type recorder struct {
	paths   map[string]string
	command process.Command
	script  string
	status  int
	output  string
}

func (r *recorder) LookPath(name string) (string, error) {
	if p, ok := r.paths[name]; ok {
		return p, nil
	}
	return "", exec.ErrNotFound
}

func (r *recorder) Run(_ context.Context, c process.Command) (process.Result, error) {
	r.command = c
	for _, a := range append([]string{c.Path}, c.Args...) {
		if body, err := os.ReadFile(filepath.FromSlash(a)); err == nil && strings.Contains(a, "vgo-local-exec-") {
			r.script = string(body)
		}
	}
	_, _ = c.Stdout.Write([]byte(r.output))
	return process.Result{ExitCode: r.status}, nil
}

func env(t *testing.T, goos string, runner process.Runner) (push.Env, *uitest.Recorder) {
	t.Helper()
	rec := &uitest.Recorder{}
	return push.Env{
		Root: t.TempDir(), UI: rec, Runner: runner,
		Platform: platform.Platform{OS: goos, UserHomeDir: func() (string, error) { return t.TempDir(), nil }},
	}, rec
}

func inline(script string, args ...string) config.LocalExecPush {
	return config.LocalExecPush{
		Inline: config.Value[string]{State: config.Set, V: script},
		Args:   config.Value[[]string]{State: config.Set, V: args},
	}
}

func TestInline(t *testing.T) {
	tests := []struct {
		goos, script, program string
		before                []string // arguments before the script
	}{
		{"linux", "echo hi", "/bin/sh", nil},
		{"linux", "#!/usr/bin/env python3\nprint()", "/usr/bin/env", []string{"python3"}},
		{"windows", "echo hi", "C:/git/sh.exe", nil},
		{"windows", "#!/usr/bin/env -S python3 -u\n", "C:/py/python3.exe", []string{"-u"}},
		{"windows", "#!/bin/bash -e\ntrue", "C:/git/bash.exe", []string{"-e"}},
	}
	for _, tt := range tests {
		t.Run(tt.goos+" "+tt.script, func(t *testing.T) {
			r := &recorder{paths: map[string]string{
				"sh": "C:/git/sh.exe", "python3": "C:/py/python3.exe", "bash": "C:/git/bash.exe",
			}, output: "out one\r\nout two", status: 7}
			e, rec := env(t, tt.goos, r)
			// A real executable bit would have a "#!" script run directly.
			if tt.goos == "linux" && runtime.GOOS != "windows" && strings.HasPrefix(tt.script, "#!") {
				t.Skip("this system runs the script by its own #! line")
			}
			status, err := Run(context.Background(), e, inline(tt.script, "a b", "c"))
			if err != nil || status != 7 {
				t.Fatal(status, err)
			}
			got := r.command.Args
			n := len(tt.before)
			if r.command.Path != tt.program || len(got) != n+3 || !slices.Equal(got[:n], tt.before) ||
				!slices.Equal(got[n+1:], []string{"a b", "c"}) {
				t.Errorf("ran %q %q", r.command.Path, got)
			}
			if r.script != tt.script {
				t.Errorf("script = %q", r.script)
			}
			if _, err := os.Stat(filepath.FromSlash(got[n])); !os.IsNotExist(err) {
				t.Errorf("the temporary script is still there: %v", err)
			}
			if r.command.Dir != e.Root || r.command.WaitDelay == 0 {
				t.Errorf("command = %+v", r.command)
			}
			if rec.Text("info") != "out one\nout two" {
				t.Errorf("output = %q", rec.Text("info"))
			}
		})
	}
}

func TestScript(t *testing.T) {
	tests := []struct{ goos, name, body, program, first string }{
		{"windows", "d.ps1", "exit", "C:/ps.exe", "-NoProfile"},
		{"windows", "d.cmd", "exit", "", ""},
		{"windows", "d.sh", "exit", "C:/git/sh.exe", ""},
		{"linux", "d.sh", "exit", "/bin/sh", ""},
	}
	for _, tt := range tests {
		t.Run(tt.goos+" "+tt.name, func(t *testing.T) {
			r := &recorder{paths: map[string]string{"sh": "C:/git/sh.exe", "powershell": "C:/ps.exe"}}
			e, _ := env(t, tt.goos, r)
			script := filepath.Join(e.Root, tt.name)
			if err := os.WriteFile(script, []byte(tt.body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Run(context.Background(), e, config.LocalExecPush{
				Script: config.Value[string]{State: config.Set, V: tt.name},
			})
			if err != nil {
				t.Fatal(err)
			}
			program := tt.program
			if program == "" {
				program = script
			}
			if r.command.Path != program || tt.first != "" && r.command.Args[0] != tt.first {
				t.Errorf("ran %q %q", r.command.Path, r.command.Args)
			}
			if _, err := os.Stat(script); err != nil {
				t.Errorf("the script of the user is gone: %v", err)
			}
		})
	}
}

func TestErrors(t *testing.T) {
	r := &recorder{paths: map[string]string{"bash": `C:\Windows\System32\bash.exe`}}
	e, _ := env(t, "windows", r)
	if _, err := Run(context.Background(), e, config.LocalExecPush{
		Script: config.Value[string]{State: config.Set, V: "missing.sh"},
	}); !errors.Is(err, ErrScript) {
		t.Errorf("missing: %v", err)
	}
	if _, err := Run(context.Background(), e, inline("true")); !errors.Is(err, ErrInterpreter) {
		t.Errorf("no sh: %v", err)
	}
	if runtime.GOOS == "windows" {
		if _, err := Run(context.Background(), e, inline("#!/bin/bash\n")); !errors.Is(err, ErrWSL) {
			t.Errorf("WSL: %v", err)
		}
	}
	e.Runner = &processtest.Fake{}
	if _, err := Run(context.Background(), env2(t, e, "linux"), inline("true")); err == nil {
		t.Error("a program that cannot start is not an error")
	}
}

func env2(t *testing.T, e push.Env, goos string) push.Env {
	t.Helper()
	e.Platform.OS = goos
	return e
}

// With a real shell, where the computer has one.
func TestRealShell(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	e, rec := env(t, runtime.GOOS, process.Exec{})
	status, err := Run(context.Background(), e, inline("echo \"got $1\"\r\necho oops >&2\r\nexit 3", "two words"))
	if err != nil || status != 3 {
		t.Fatal(sh, status, err)
	}
	if rec.Text("info") != "got two words" || rec.Text("warn") != "oops" {
		t.Errorf("said %q and %q", rec.Text("info"), rec.Text("warn"))
	}
}

package trigger

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

// programs is a process.Runner that records what it is asked to run.
type programs struct {
	runs []process.Command
	// reply answers the run of a line: the program and its arguments.
	reply func(ctx context.Context, line string, c process.Command) (process.Result, error)
}

func (p *programs) LookPath(name string) (string, error) {
	if name == "pwsh" || name == "powershell" {
		return "/bin/" + name, nil
	}
	return "", exec.ErrNotFound
}

func (p *programs) Run(ctx context.Context, c process.Command) (process.Result, error) {
	p.runs = append(p.runs, c)
	if p.reply == nil {
		return process.Result{}, nil
	}
	return p.reply(ctx, strings.Join(append([]string{c.Path}, c.Args...), " "), c)
}

func (p *programs) lines() []string {
	var out []string
	for _, c := range p.runs {
		out = append(out, strings.Join(append([]string{c.Path}, c.Args...), " "))
	}
	return out
}

func host(goos string, env map[string]string) platform.Platform {
	return platform.Platform{
		OS:          goos,
		LookupEnv:   func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		UserHomeDir: func() (string, error) { return filepath.FromSlash("/home/me"), nil },
	}
}

func inline(line string) *config.Trigger {
	return &config.Trigger{Action: "up", Run: &config.HostScript{Inline: line}, ExitCodes: []int{0}}
}

func before(t ...*config.Trigger) config.Triggers { return config.Triggers{Before: t} }

func machine(u *uitest.Recorder) Machine {
	return Machine{Name: "web", Root: filepath.FromSlash("/project"), UI: u}
}

func want(t *testing.T, what string, got []string, expected ...string) {
	t.Helper()
	if !slices.Equal(got, expected) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, expected)
	}
}

func TestFireRunsWhatAppliesInOrder(t *testing.T) {
	p := &programs{reply: func(_ context.Context, line string, c process.Command) (process.Result, error) {
		_, _ = c.Stdout.Write([]byte("out of " + line + "\r\nhalf"))
		_, _ = c.Stderr.Write([]byte("err of " + line + "\n"))
		return process.Result{}, nil
	}}
	first := inline("first")
	first.Name, first.Info, first.Warn = "n", "some info", "a warning"
	other := inline("other")
	other.Action = "halt"
	elsewhere := inline("elsewhere")
	elsewhere.OnlyOn = []config.MachineMatch{{Name: "db"}}
	ignored := inline("ignored")
	ignored.Action, ignored.Ignore = "all", []string{"up"}
	all := inline("all")
	all.Action = "all"
	after := inline("never-before")

	u := &uitest.Recorder{}
	x := Executor{Runner: p, Platform: host("linux", nil)}
	triggers := config.Triggers{
		Before: []*config.Trigger{first, other, elsewhere, ignored, all},
		After:  []*config.Trigger{after},
	}
	if err := x.Fire(t.Context(), Before, "up", triggers, machine(u)); err != nil {
		t.Fatal(err)
	}
	want(t, "programs", p.lines(), "first", "all")
	var said []string
	for _, m := range u.Messages() {
		said = append(said, m.Kind+": "+m.Text)
	}
	want(t, "messages", said,
		"info: Running action triggers before up ...",
		"info: Running trigger: n...", "info: some info", "warn: a warning",
		"detail: Running local: Inline script\nfirst",
		"detail: out of first", "detail: err of first", "detail: half",
		"info: Running trigger...",
		"detail: Running local: Inline script\nall",
		"detail: out of all", "detail: err of all", "detail: half")

	p.runs = nil
	if err := x.Fire(t.Context(), After, "up", triggers, machine(u)); err != nil {
		t.Fatal(err)
	}
	want(t, "after", p.lines(), "never-before")
}

func TestFireSaysNothingWithoutTriggers(t *testing.T) {
	u := &uitest.Recorder{}
	err := Executor{Platform: host("linux", nil)}.Fire(t.Context(), Before, "halt", before(inline("x")), machine(u))
	if err != nil || len(u.Messages()) != 0 {
		t.Errorf("error %v, messages %v", err, u.Messages())
	}
}

func TestOnErrorAndExitCodes(t *testing.T) {
	status := func(_ context.Context, line string, _ process.Command) (process.Result, error) {
		if line == "gone" {
			return process.Result{}, exec.ErrNotFound
		}
		return process.Result{ExitCode: 3}, nil
	}
	for _, tc := range []struct {
		name  string
		first *config.Trigger
		goOn  bool
		err   error
		runs  []string
	}{
		{name: "halt", first: inline("fails"), err: ErrBadExit, runs: []string{"fails"}},
		{name: "continue", first: inline("fails"), goOn: true, runs: []string{"fails", "next"}},
		{name: "cannot start", first: inline("gone"), err: ErrRun, runs: []string{"gone"}},
		{name: "cannot start, continue", first: inline("gone"), goOn: true, runs: []string{"gone", "next"}},
		{name: "accepted", first: inline("fails"), runs: []string{"fails", "next"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &programs{reply: status}
			tc.first.ContinueOnError = tc.goOn
			if tc.name == "accepted" {
				tc.first.ExitCodes = []int{0, 3}
			}
			next := inline("next")
			next.ExitCodes = []int{3}
			u := &uitest.Recorder{}
			err := Executor{Runner: p, Platform: host("linux", nil)}.
				Fire(t.Context(), Before, "up", before(tc.first, next), machine(u))
			if !errors.Is(err, tc.err) || (tc.err == nil && err != nil) {
				t.Errorf("error = %v, want %v", err, tc.err)
			}
			want(t, "programs", p.lines(), tc.runs...)
			if tc.goOn && !strings.Contains(u.Text("warn"), "continue on error") {
				t.Errorf("warnings: %q", u.Text("warn"))
			}
		})
	}
}

func TestAbort(t *testing.T) {
	p := &programs{}
	stop := inline("never")
	stop.Abort, stop.Info = 7, "stopping here"
	u := &uitest.Recorder{}
	err := Executor{Runner: p, Platform: host("linux", nil)}.
		Fire(t.Context(), Before, "up", before(stop, inline("nor-this")), machine(u))
	if !errors.Is(err, ErrAbort) || apperr.ExitCode(err) != 7 {
		t.Errorf("error = %v with exit status %d, want an abort with 7", err, apperr.ExitCode(err))
	}
	want(t, "programs", p.lines())
	if !strings.Contains(u.Text("info"), "stopping here") {
		t.Errorf("info: %q", u.Text("info"))
	}
}

func TestInterruptEndsTheRunningCommand(t *testing.T) {
	for _, way := range []string{"interrupt", "context"} {
		t.Run(way, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			interrupt := make(chan struct{})
			p := &programs{reply: func(running context.Context, _ string, _ process.Command) (process.Result, error) {
				if way == "interrupt" {
					close(interrupt)
				} else {
					cancel()
				}
				<-running.Done()
				return process.Result{}, running.Err()
			}}
			slow := inline("slow")
			slow.ContinueOnError = true // an interrupt is not passed over
			err := Executor{Runner: p, Platform: host("linux", nil), Interrupt: interrupt}.
				Fire(ctx, Before, "up", before(slow, inline("next")), machine(&uitest.Recorder{}))
			if !errors.Is(err, action.ErrInterrupted) {
				t.Errorf("error = %v, want an interrupt", err)
			}
			want(t, "programs", p.lines(), "slow")
		})
	}
}

func TestHostCommands(t *testing.T) {
	project := filepath.FromSlash("/project")
	script := filepath.Join(project, "s.sh")
	ps := "/bin/pwsh -NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -Command "
	list := config.ShellArgs{Values: []string{"-Name", "a b", "it's", "$x"}, List: true}
	for _, tc := range []struct {
		name string
		os   string
		env  map[string]string
		run  config.HostScript
		path string
		args []string
	}{
		{name: "words", os: "linux", run: config.HostScript{Inline: `bash -c 'echo "a b" > f' c\ d "e\$f" ''`},
			path: "bash", args: []string{"-c", `echo "a b" > f`, "c d", "e$f", ""}},
		{name: "nothing expanded", os: "darwin", run: config.HostScript{Inline: "echo $HOME && ls"},
			path: "echo", args: []string{"$HOME", "&&", "ls"}},
		{name: "list args", os: "linux", run: config.HostScript{Path: "s.sh", Args: list},
			path: script, args: list.Values},
		{name: "one string", os: "linux", run: config.HostScript{Path: "s.sh", Args: config.ShellArgs{Values: []string{"-a 'b c'"}}}},
		{name: "home", os: "linux", run: config.HostScript{Path: "~/s.sh"}, path: filepath.FromSlash("/home/me/s.sh")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "one string" {
				tc.path, tc.args = script, []string{"-a", "b c"}
			}
			p := &programs{}
			tr := &config.Trigger{Action: "up", Run: &tc.run, ExitCodes: []int{0}}
			err := Executor{Runner: p, Platform: host(tc.os, tc.env)}.
				Fire(t.Context(), Before, "up", before(tr), machine(&uitest.Recorder{}))
			if err != nil {
				t.Fatal(err)
			}
			if len(p.runs) != 1 || p.runs[0].Path != tc.path || !slices.Equal(p.runs[0].Args, tc.args) {
				t.Errorf("ran %q, want %q %q", p.lines(), tc.path, tc.args)
			}
			if p.runs[0].WaitDelay == 0 || p.runs[0].Dir != "" {
				t.Errorf("wait delay %v, directory %q", p.runs[0].WaitDelay, p.runs[0].Dir)
			}
		})
	}

	windows := func(run config.HostScript, env map[string]string) string {
		p := &programs{}
		tr := &config.Trigger{Action: "up", Run: &run, ExitCodes: []int{0}}
		err := Executor{Runner: p, Platform: host("windows", env)}.
			Fire(t.Context(), Before, "up", before(tr), machine(&uitest.Recorder{}))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(p.lines(), "\n")
	}
	want(t, "inline on Windows", []string{windows(config.HostScript{Inline: `Write-Host "a b"; exit 0`}, nil)},
		ps+`Write-Host "a b"; exit 0`)
	want(t, "script on Windows", []string{windows(config.HostScript{Path: "s.sh", Args: list}, nil)},
		ps+"& '"+script+"' -Name 'a b' 'it''s' '$x'")
	preferred := windows(config.HostScript{Inline: "x"}, map[string]string{"VAGRANT_PREFERRED_POWERSHELL": "powershell.exe"})
	if !strings.HasPrefix(preferred, "/bin/powershell ") {
		t.Errorf("ran %q, want the preferred PowerShell", preferred)
	}
}

func TestBadCommandLines(t *testing.T) {
	for _, line := range []string{`echo "open`, `echo 'open`, "a\x00b", `""x'`} {
		p := &programs{}
		err := Executor{Runner: p, Platform: host("linux", nil)}.
			Fire(t.Context(), Before, "up", before(inline(line)), machine(&uitest.Recorder{}))
		if !errors.Is(err, ErrRun) || len(p.runs) != 0 {
			t.Errorf("%q: error %v, ran %q", line, err, p.lines())
		}
	}
}

func TestRunRemote(t *testing.T) {
	script := &config.Provisioner{Type: "shell"}
	remote := func(goOn bool) *config.Trigger {
		return &config.Trigger{Action: "halt", RunRemote: script, ContinueOnError: goOn}
	}
	state := func(s string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return s, nil }
	}
	x := Executor{Platform: host("linux", nil)}
	triggers := func(goOn bool) config.Triggers { return before(remote(goOn)) }

	var ran []*config.Provisioner
	m := machine(&uitest.Recorder{})
	m.State, m.Script = state("running"), func(_ context.Context, p *config.Provisioner) error {
		ran = append(ran, p)
		return nil
	}
	if err := x.Fire(t.Context(), Before, "halt", triggers(false), m); err != nil || len(ran) != 1 || ran[0] != script {
		t.Errorf("error %v, ran %v", err, ran)
	}

	m.State = state("poweroff")
	if err := x.Fire(t.Context(), Before, "halt", triggers(false), m); !errors.Is(err, ErrNotRunning) || len(ran) != 1 {
		t.Errorf("stopped machine: error %v, ran %d", err, len(ran))
	}
	u := &uitest.Recorder{}
	m.UI = u
	if err := x.Fire(t.Context(), Before, "halt", triggers(true), m); err != nil || !strings.Contains(u.Text("error"), "poweroff") {
		t.Errorf("stopped machine, continue: error %v, said %q", err, u.Text("error"))
	}

	m.State, m.Script = state("running"), nil
	if err := x.Fire(t.Context(), Before, "halt", triggers(false), m); !errors.Is(err, ErrNoScripts) {
		t.Errorf("provider without scripts: %v", err)
	}
}

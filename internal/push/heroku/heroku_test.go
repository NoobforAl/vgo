package heroku

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process/processtest"
	"github.com/NoobforAl/vgo/internal/push"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

func value(s string) config.Value[string] { return config.Value[string]{State: config.Set, V: s} }

func settings() config.HerokuPush {
	return config.HerokuPush{Dir: value("my-app"), GitBin: value("git"), Remote: value("heroku")}
}

// setup is a project with a repository in "my-app", and the answers of git.
func setup(t *testing.T, responses map[string]processtest.Response) (push.Env, *processtest.Fake, *uitest.Recorder, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "my-app")
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	fake := &processtest.Fake{Paths: map[string]string{"git": "git"}, Responses: map[string]processtest.Response{}}
	for line, r := range responses {
		fake.Responses["git -C "+dir+" "+line] = r
	}
	rec := &uitest.Recorder{}
	return push.Env{
		Root: root, UI: rec, Runner: fake,
		Platform: platform.Platform{OS: "linux", UserHomeDir: func() (string, error) { return root, nil }},
	}, fake, rec, dir
}

func lines(fake *processtest.Fake, dir string) []string {
	var out []string
	for _, c := range fake.Calls() {
		out = append(out, strings.TrimPrefix(processtest.Line(c), "git -C "+dir+" "))
	}
	return out
}

func TestAddsTheRemoteAndPushes(t *testing.T) {
	const url = "https://git.heroku.com/my-app.git"
	env, fake, rec, dir := setup(t, map[string]processtest.Response{
		"symbolic-ref HEAD":                  {Stdout: "refs/heads/main\n"},
		"remote":                             {Stdout: "origin\n"},
		"remote add heroku " + url:           {},
		"push heroku refs/heads/main:master": {Stderr: "remote: Building\n"},
	})
	if err := Run(context.Background(), env, settings()); err != nil {
		t.Fatal(err)
	}
	want := []string{"symbolic-ref HEAD", "remote", "remote add heroku " + url, "push heroku refs/heads/main:master"}
	if got := lines(fake, dir); !slices.Equal(got, want) {
		t.Errorf("ran %q", got)
	}
	if rec.Text("warn") != "remote: Building" {
		t.Errorf("output = %q", rec.Text("warn"))
	}
}

func TestKeepsARemoteThatIsThere(t *testing.T) {
	env, fake, _, dir := setup(t, map[string]processtest.Response{
		"symbolic-ref HEAD":             {Stdout: "refs/heads/x\n"},
		"remote":                        {Stdout: "origin\r\nprod\r\n"},
		"push prod refs/heads/x:master": {},
	})
	cfg := settings()
	cfg.Remote = value("prod")
	if err := Run(context.Background(), env, cfg); err != nil {
		t.Fatal(err)
	}
	if got := lines(fake, dir); len(got) != 3 {
		t.Errorf("ran %q", got)
	}
}

func TestErrors(t *testing.T) {
	head := processtest.Response{Stdout: "refs/heads/main\n"}
	tests := []struct {
		name      string
		responses map[string]processtest.Response
		set       func(*config.HerokuPush)
		want      error
	}{
		{"no git", nil, func(c *config.HerokuPush) { c.GitBin = value("nogit") }, ErrGitNotFound},
		{"no repository", nil, func(c *config.HerokuPush) { c.Dir = value(".") }, ErrNotARepository},
		{"detached", map[string]processtest.Response{
			"symbolic-ref HEAD": {ExitCode: 128, Stderr: "fatal: ref HEAD is not a symbolic ref"},
		}, nil, ErrNoBranch},
		{"remote fails", map[string]processtest.Response{
			"symbolic-ref HEAD": head, "remote": {ExitCode: 1},
		}, nil, ErrCommand},
		{"push fails", map[string]processtest.Response{
			"symbolic-ref HEAD": head, "remote": {Stdout: "heroku\n"},
			"push heroku refs/heads/main:master": {ExitCode: 1},
		}, nil, ErrCommand},
		{"app name", map[string]processtest.Response{
			"symbolic-ref HEAD": head, "remote": {},
		}, func(c *config.HerokuPush) { c.App = value("a/../b") }, ErrAppName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, _, _, _ := setup(t, tt.responses)
			cfg := settings()
			if tt.set != nil {
				tt.set(&cfg)
			}
			if err := Run(context.Background(), env, cfg); !errors.Is(err, tt.want) {
				t.Errorf("got %v", err)
			}
		})
	}
}

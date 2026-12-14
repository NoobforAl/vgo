package push

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/ui"
)

// runner says what it was given, as a script that prints its arguments would.
type runner struct {
	ran    []process.Command
	status int
}

func (r *runner) LookPath(name string) (string, error) { return name, nil }

func (r *runner) Run(_ context.Context, c process.Command) (process.Result, error) {
	r.ran = append(r.ran, c)
	_, _ = io.WriteString(c.Stdout, "args: "+strings.Join(c.Args[1:], " ")+"\n")
	return process.Result{ExitCode: r.status}, nil
}

// invoke runs "vgo push" in a project with the given configure body, on a
// console that scrubs as the real one does.
func invoke(t *testing.T, body string, r process.Runner, args ...string) (int, string, error) {
	t.Helper()
	root := t.TempDir()
	content := "Vagrant.configure(\"2\") do |config|\n" + body + "\nend\n"
	if err := os.WriteFile(filepath.Join(root, "Vagrantfile"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	scrubber := &secrets.Scrubber{}
	env := map[string]string{"VGO_HOME": filepath.Join(root, "home")}
	code, err := Command().Run(context.Background(), &cli.Invocation{
		Args:     args,
		UI:       ui.New(ui.SelectMode(ui.Selection{NoColor: true}), ui.Config{Out: &out, Err: &out, Scrubber: scrubber}),
		Scrubber: scrubber,
		Runner:   r,
		Log:      slog.New(slog.DiscardHandler),
		Platform: platform.Platform{
			OS:          "linux",
			LookupEnv:   func(k string) (string, bool) { v, ok := env[k]; return v, ok },
			UserHomeDir: func() (string, error) { return root, nil },
			Getwd:       func() (string, error) { return root, nil },
		},
	})
	return code, out.String(), err
}

const two = `config.push.define "local-exec" do |l|
  l.inline = "true"
  l.args = "first"
end
config.push.define "other", strategy: "local-exec" do |l|
  l.inline = "true"
  l.args = "second"
end`

func TestRunsTheNamedPush(t *testing.T) {
	r := &runner{}
	code, out, err := invoke(t, two, r, "other")
	if code != 0 || err != nil || len(r.ran) != 1 || !strings.Contains(out, "args: second") {
		t.Fatal(code, err, out)
	}
}

func TestTheStatusOfTheScriptIsReturned(t *testing.T) {
	code, _, err := invoke(t, "config.push.define \"local-exec\" do |l|\n l.inline = \"true\"\nend", &runner{status: 5})
	if code != 5 || err != nil {
		t.Fatal(code, err)
	}
}

func TestPasswordsAreScrubbed(t *testing.T) {
	body := `config.push.define "ftp" do |p|
  p.host = "h"
  p.username = "u"
  p.password = "hunter2"
end
config.push.define "local-exec" do |l|
  l.inline = "true"
  l.args = ["--password", "hunter2"]
end`
	_, out, err := invoke(t, body, &runner{}, "local-exec")
	if err != nil || !strings.Contains(out, "args: --password *****") || strings.Contains(out, "hunter2") {
		t.Errorf("%v: %q", err, out)
	}
}

func TestErrors(t *testing.T) {
	tests := []struct {
		name, body string
		args       []string
		want       error
		text       string
	}{
		{"none defined", "", nil, ErrNoPushes, "config.push.define"},
		{"name needed", two, nil, ErrNameRequired, "local-exec\n    other"},
		{"unknown name", two, []string{"prod"}, ErrNotDefined, "'prod'"},
		{"too many", two, []string{"a", "b"}, cli.ErrInvalidOptions, ""},
		{"atlas", `config.push.define "atlas"`, nil, ErrAtlas, "shut the Atlas service down"},
		{"invalid", `config.push.define "ftp"`, nil, load.ErrInvalidConfig, "host is required"},
		{"unreadable", `config.push.define "s3"`, nil, load.ErrInvalidConfig, "unknown strategy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &runner{}
			code, _, err := invoke(t, tt.body, r, tt.args...)
			if code != 1 || !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.text) {
				t.Errorf("code %d, err %v", code, err)
			}
			if len(r.ran) != 0 {
				t.Errorf("ran %+v", r.ran)
			}
		})
	}
}

func TestHelpRunsNothing(t *testing.T) {
	r := &runner{}
	code, out, err := invoke(t, two, r, "--help")
	if code != 0 || err != nil || !strings.Contains(out, "Usage: vgo push") || len(r.ran) != 0 {
		t.Fatal(code, err, out)
	}
}

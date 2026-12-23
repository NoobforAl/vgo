package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/ui"
)

func fakeEnv(env map[string]string) platform.Platform {
	return platform.Platform{LookupEnv: func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}}
}

func TestLogOptions(t *testing.T) {
	tests := []struct {
		name            string
		env             map[string]string
		globals         cli.Globals
		level, file     string
		timestampWanted bool
	}{
		{name: "off by default"},
		{name: "from the environment", env: map[string]string{"VAGRANT_LOG": "warn"}, level: "warn"},
		{name: "debug flag wins", env: map[string]string{"VAGRANT_LOG": "warn"}, globals: cli.Globals{Debug: true}, level: "debug"},
		{name: "file alone is not ignored", globals: cli.Globals{LogFile: "a.log"}, level: "info", file: "a.log"},
		{name: "flag wins over variable", env: map[string]string{"VAGRANT_LOG_FILE": "env.log"}, globals: cli.Globals{LogFile: "flag.log"}, level: "info", file: "flag.log"},
		{name: "empty timestamp variable counts", env: map[string]string{"VAGRANT_LOG_TIMESTAMP": ""}, timestampWanted: true},
	}
	for _, tt := range tests {
		got := logOptions(fakeEnv(tt.env), tt.globals)
		if got.Level != tt.level || got.File != tt.file || got.Timestamp != tt.timestampWanted {
			t.Errorf("%s: got level=%q file=%q timestamp=%v", tt.name, got.Level, got.File, got.Timestamp)
		}
	}
}

func TestProgressSettings(t *testing.T) {
	plain, bar := ui.ProgressPlain, ui.ProgressBar
	if got := progressStyle(fakeEnv(nil), cli.Globals{}, true); got != bar {
		t.Errorf("on a terminal: %d", got)
	}
	if got := progressStyle(fakeEnv(map[string]string{"VGO_NO_PROGRESS": ""}), cli.Globals{}, true); got != plain {
		t.Errorf("with VGO_NO_PROGRESS: %d", got)
	}
	if got := progressStyle(fakeEnv(nil), cli.Globals{NoProgress: true}, true); got != plain {
		t.Errorf("with --no-progress: %d", got)
	}

	noColor := fakeEnv(map[string]string{"VAGRANT_NO_COLOR": "1"})
	for _, tt := range []struct {
		name      string
		env       platform.Platform
		globals   cli.Globals
		supported bool
		want      bool
	}{
		{"supported", fakeEnv(nil), cli.Globals{}, true, true},
		{"unsupported", fakeEnv(nil), cli.Globals{}, false, false},
		{"--no-color", fakeEnv(nil), cli.Globals{NoColor: true}, true, false},
		{"VAGRANT_NO_COLOR", noColor, cli.Globals{}, true, false},
		{"forced", noColor, cli.Globals{Color: true}, false, true},
	} {
		if got := barColor(tt.env, tt.globals, tt.supported); got != tt.want {
			t.Errorf("%s: color = %v", tt.name, got)
		}
	}

	for _, tt := range []struct {
		os   string
		env  map[string]string
		want bool
	}{
		{"windows", nil, true},
		{"linux", nil, false},
		{"linux", map[string]string{"LANG": "en_US.UTF-8"}, true},
		{"darwin", map[string]string{"LC_CTYPE": "UTF-8"}, true},
		{"linux", map[string]string{"LC_ALL": "C", "LANG": "en_US.UTF-8"}, false},
	} {
		host := fakeEnv(tt.env)
		host.OS = tt.os
		if got := unicodeTerminal(host); got != tt.want {
			t.Errorf("%s %v: unicode = %v", tt.os, tt.env, got)
		}
	}
}

func TestEnvSecrets(t *testing.T) {
	s := &secrets.Scrubber{}
	addEnvSecrets(s, []string{"VAGRANT_CLOUD_TOKEN=abc123", "VGO_HOME=/h", "OTHER_PASSWORD=keep"})
	if got := s.Scrub("abc123 /h keep"); got != "***** /h keep" {
		t.Errorf("got %q", got)
	}
}

// TestBinary builds vgo and runs it the way a user would.
func TestBinary(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "vgo")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	// Nothing from the developer's own environment may change the results.
	var env []string
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); !isVgoVariable(strings.ToUpper(name)) {
			env = append(env, kv)
		}
	}
	env = append(env, "VGO_HOME="+filepath.Join(dir, "home"), "VAGRANT_CLOUD_TOKEN=s3cretvalue")
	logFile := filepath.Join(dir, "vgo.log")

	// Projects for "validate", one directory each, away from dir.
	project := func(body string) string {
		root := t.TempDir()
		content := "Vagrant.configure(\"2\") do |c|\n" + body + "\nend\n"
		if err := os.WriteFile(filepath.Join(root, "Vagrantfile"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return root
	}
	valid := project(`c.vm.box = "a"`)
	invalid := project("c.vagrant.sensitive = \"my secret host\"\nc.vm.box = \"a\"\nc.vm.hostname = \"my secret host\"")

	tests := []struct {
		name string
		args []string
		exit int
		want []string
	}{
		{"version", []string{"--version"}, 0, []string{"vgo " + version}},
		// Every command is done; those that never will be say so.
		{"help marks unsupported commands", []string{"--help"}, 0, []string{"Common commands:", "(not yet)"}},
		{"completion script", []string{"autocomplete", "script", "bash"}, 0, []string{"complete -o default -F _vgo vgo"}},
		{"a machine command outside a project", []string{"up"}, 1, []string{"A Vagrant environment is required"}},
		{"unsupported command", []string{"cloud", "auth", "login"}, 2, []string{"not implemented yet", "panic: not implemented right now"}},
		{"machine readable error", []string{"--machine-readable", "cap"}, 2, []string{",,error-exit,VGo::Errors::not_implemented,"}},
		{"flags after -- are not global", []string{"cap", "--", "--version"}, 2, []string{"not implemented yet"}},
		{"unknown command", []string{"nonsense"}, 1, []string{"Usage: vgo"}},
		{"install list", []string{"install", "--list"}, 0, []string{"virtualbox", "hyperv"}},
		{"log file", []string{"--log-file", logFile, "version"}, 0, []string{"Installed Version: " + version}},
		{"verify state", []string{"verify", "state"}, 0, []string{"Verified: no problems found."}},
		{"verify box", []string{"verify", "box"}, 0, []string{"Verified: no problems found."}},
		{"box list", []string{"box", "list"}, 0, []string{"no installed boxes"}},
		{"validate without a project", []string{"validate"}, 1, []string{"Vagrant environment"}},
	}
	projects := []struct {
		name, dir string
		exit      int
		want      []string
	}{
		{"validate", valid, 0, []string{"Vagrantfile validated successfully."}},
		{"validate hides secrets", invalid, 1, []string{"hostname", "*****"}},
	}
	for _, tt := range projects {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(bin, "validate")
			cmd.Env, cmd.Dir = env, tt.dir
			out, err := cmd.CombinedOutput()
			if (err != nil) != (tt.exit != 0) || cmd.ProcessState.ExitCode() != tt.exit {
				t.Errorf("exit %d, want %d: %v\n%s", cmd.ProcessState.ExitCode(), tt.exit, err, out)
			}
			for _, want := range tt.want {
				if !strings.Contains(string(out), want) {
					t.Errorf("output does not contain %q:\n%s", want, out)
				}
			}
			if strings.Contains(string(out), "my secret host") {
				t.Errorf("secret shown:\n%s", out)
			}
		})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(bin, tt.args...)
			cmd.Env, cmd.Dir = env, dir
			out, err := cmd.CombinedOutput()
			code := 0
			if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
				code = exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != tt.exit {
				t.Errorf("exit %d, want %d\n%s", code, tt.exit, out)
			}
			for _, want := range tt.want {
				if !strings.Contains(string(out), want) {
					t.Errorf("output does not contain %q:\n%s", want, out)
				}
			}
		})
	}

	log, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{" INFO vagrant::bin::vagrant: `vgo` invoked:", `VAGRANT_CLOUD_TOKEN="*****"`} {
		if !strings.Contains(string(log), want) {
			t.Errorf("log does not contain %q:\n%s", want, log)
		}
	}
	if strings.Contains(string(log), "s3cretvalue") {
		t.Errorf("secret written to the log:\n%s", log)
	}
}

package verify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

type fixture struct {
	t    *testing.T
	root string
	p    platform.Platform
}

// newFixture makes a project that defines one machine, "default".
func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	env := map[string]string{"VGO_HOME": filepath.Join(root, "home")}
	f := &fixture{t: t, root: root, p: platform.Platform{
		OS:          "linux",
		LookupEnv:   func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		UserHomeDir: func() (string, error) { return root, nil },
		Getwd:       func() (string, error) { return root, nil },
	}}
	f.write("Vagrantfile", "Vagrant.configure(\"2\") do |c|\n c.vm.box = \"a\"\nend\n")
	return f
}

func (f *fixture) write(name, content string) {
	f.t.Helper()
	path := filepath.Join(f.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// machine records a created machine and, if indexed, its index entry.
func (f *fixture) machine(name string, indexed bool) *state.Machine {
	f.t.Helper()
	project, err := state.NewProject(f.p, f.root)
	f.must(err)
	m, err := project.Machine(name, "virtualbox")
	f.must(err)
	f.must(m.SetID("vm-" + name))
	if !indexed {
		return m
	}
	home, err := state.NewHome(f.p)
	f.must(err)
	entry, err := home.Index().Set(context.Background(), state.Entry{
		Name: name, Provider: "virtualbox", State: "running",
		ProjectDir: f.root, DotfileDir: project.Dir(), VagrantfileName: "Vagrantfile",
	})
	f.must(err)
	f.must(m.WriteFile("index_uuid", []byte(entry.ID)))
	return m
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) run(args ...string) (int, string, error) {
	rec := &uitest.Recorder{}
	code, err := Command().Run(context.Background(), &cli.Invocation{
		Args: args, UI: rec, Platform: f.p, Scrubber: &secrets.Scrubber{},
	})
	return code, rec.Text(), err
}

func TestCleanProject(t *testing.T) {
	f := newFixture(t)
	f.machine("default", true)
	for _, sub := range []string{"project", "state"} {
		code, out, err := f.run(sub)
		if code != 0 || err != nil || out != "Verified: no problems found." {
			t.Errorf("%s: %d %v %q", sub, code, err, out)
		}
	}
}

func TestNothingIsWritten(t *testing.T) {
	f := newFixture(t)
	for _, sub := range []string{"project", "state"} {
		if code, out, err := f.run(sub); code != 0 || err != nil {
			t.Fatal(code, out, err)
		}
	}
	entries, err := os.ReadDir(f.root)
	f.must(err)
	if len(entries) != 1 {
		t.Errorf("verify created files: %v", entries)
	}
}

func TestProblems(t *testing.T) {
	tests := []struct {
		name  string
		sub   string
		setup func(f *fixture)
		fails bool
		want  string
	}{
		{
			name: "invalid configuration", sub: "project", fails: true, want: "hostname",
			setup: func(f *fixture) {
				f.write("Vagrantfile", "Vagrant.configure(\"2\") do |c|\n c.vm.box = \"a\"\n c.vm.hostname = \"a b\"\nend\n")
			},
		},
		{
			name: "machine no longer defined", sub: "project", want: `"old" has data`,
			setup: func(f *fixture) { f.machine("old", true) },
		},
		{
			name: "empty id", sub: "project", fails: true, want: "id file is empty",
			setup: func(f *fixture) {
				m := f.machine("default", true)
				f.must(m.WriteFile("id", nil))
			},
		},
		{
			name: "someone else's project directory", sub: "project", fails: true, want: ".vgo",
			setup: func(f *fixture) { f.write(".vgo/something", "x") },
		},
		{
			name: "stale index entry", sub: "state", want: "is stale",
			setup: func(f *fixture) {
				m := f.machine("default", true)
				f.must(m.Delete())
			},
		},
		{
			name: "entry and machine disagree", sub: "state", fails: true, want: "belongs to entry",
			setup: func(f *fixture) {
				m := f.machine("default", true)
				f.must(m.WriteFile("index_uuid", []byte("0123456789abcdef0123456789abcdef")))
			},
		},
		{
			name: "machine missing from the index", sub: "state", fails: true, want: "not in the machine index",
			setup: func(f *fixture) { f.machine("default", false) },
		},
		{
			name: "corrupt index", sub: "state", fails: true, want: "cannot be read",
			setup: func(f *fixture) {
				f.machine("default", true)
				f.write("home/data/machine-index/index", "{")
			},
		},
		{
			name: "broken configuration", sub: "state", want: "were not checked",
			setup: func(f *fixture) { f.write("Vagrantfile", "nonsense(") },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			tt.setup(f)
			code, out, err := f.run(tt.sub)
			if tt.fails != (code == 1 && errors.Is(err, ErrMismatch)) || (!tt.fails && err != nil) {
				t.Errorf("code %d, err %v", code, err)
			}
			if !strings.Contains(out, tt.want) {
				t.Errorf("output does not contain %q:\n%s", tt.want, out)
			}
			if tt.fails && strings.Contains(out, "no problems") {
				t.Errorf("claimed success:\n%s", out)
			}
		})
	}
}

func TestSubcommands(t *testing.T) {
	f := newFixture(t)
	f.write("data", "abc")
	const sum = "sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	path := filepath.Join(f.root, "data")
	if code, out, err := f.run("file", path, "--checksum", sum); code != 0 || err != nil || !strings.Contains(out, "no problems") {
		t.Errorf("file: %d %v %q", code, err, out)
	}
	if code, out, err := f.run("file", path, "--checksum", "sha256:"+strings.Repeat("0", 64)); code != 1 || !errors.Is(err, box.ErrChecksumMismatch) || strings.Contains(out, "no problems") {
		t.Errorf("wrong checksum: %d %v %q", code, err, out)
	}
	if code, out, err := f.run("box"); code != 0 || err != nil {
		t.Errorf("no boxes: %d %v %q", code, err, out)
	}
	if _, _, err := f.run("box", "nothing"); !errors.Is(err, box.ErrNotFound) {
		t.Errorf("missing box: %v", err)
	}
	if _, _, err := f.run("file", path); !errors.Is(err, errNoChecksum) {
		t.Errorf("no checksum: %v", err)
	}
	for _, args := range [][]string{nil, {"nonsense"}, {"state", "extra"}, {"file"}, {"state", "--checksum", sum}} {
		if _, _, err := f.run(args...); !errors.Is(err, cli.ErrInvalidOptions) {
			t.Errorf("%v: %v", args, err)
		}
	}
}

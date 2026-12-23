package autocomplete

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/internal/pluginstore"
	"github.com/NoobforAl/vgo/internal/process/processtest"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

func ok(context.Context, *cli.Invocation) (int, error) { return 0, nil }

// table is a command table with the cases that completion tells apart.
func table() []cli.Command {
	return cli.NewApp(
		Command(Sources{}),
		cli.Command{Name: "box", Synopsis: "manages boxes", Run: withFlags(func(fs *pflag.FlagSet) {
			fs.String("provider", "", "")
			fs.BoolP("force", "f", false, "Overwrite")
			fs.StringP("architecture", "a", "", "")
			fs.String("cacert", "", "")
			fs.String("checksum-type", "", "")
		})},
		cli.Command{Name: "up", Synopsis: "starts", Run: withFlags(func(fs *pflag.FlagSet) {
			fs.String("provider", "", "Back the machine with a `name`")
			project.Negatable(fs, "parallel", true, "Work side by side")
		})},
		cli.Command{Name: "status", Synopsis: "shows", Run: withFlags(func(*pflag.FlagSet) {})},
		cli.Command{Name: "destroy", Synopsis: "a synopsis with \x1b[31m control\tcharacters", Run: withFlags(func(*pflag.FlagSet) {})},
		cli.Command{Name: "ssh", Synopsis: "connects", Run: withFlags(func(fs *pflag.FlagSet) {
			fs.StringP("command", "c", "", "Run a command")
			fs.BoolP("plain", "p", false, "")
		})},
		cli.Command{Name: "plugin", Synopsis: "manages plugins", Run: withFlags(func(fs *pflag.FlagSet) {
			fs.String("type", "", "")
		})},
		cli.Command{Name: "snapshot", Run: withFlags(func(fs *pflag.FlagSet) { fs.Bool("no-start", false, "") })},
		cli.Command{Name: "push", Run: withFlags(func(*pflag.FlagSet) {})},
		cli.Command{Name: "verify", Run: withFlags(func(fs *pflag.FlagSet) { fs.String("checksum", "", "") })},
		cli.Command{Name: "_hidden", Synopsis: "never offered", Run: ok},
		// As a plugin adds it: completion must never run it.
		cli.Command{Name: "fromplugin", Synopsis: "of a plugin", Run: func(context.Context, *cli.Invocation) (int, error) {
			panic("completion ran the command of a plugin")
		}},
	).Commands()
}

// withFlags is a command that only parses its options.
func withFlags(add func(*pflag.FlagSet)) func(context.Context, *cli.Invocation) (int, error) {
	return func(_ context.Context, inv *cli.Invocation) (int, error) {
		fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
		add(fs)
		if _, done, err := inv.Parse(fs, "Usage"); err != nil || !done {
			panic("completion ran a command")
		}
		return 0, nil
	}
}

// snapshotNames are the providers whose snapshots can be read from files.
var snapshotNames = map[string]func(string) []string{
	"virtualbox": func(id string) []string {
		return map[string][]string{
			"id-web": {"base", "with space", "--hostile", "only web"},
			"id-db":  {"with space", "base", "only db"},
		}[id]
	},
}

// sources are what the command under test completes from.
func sources(p platform.Platform) Sources {
	registry := &plugin.Registry{}
	for _, name := range []string{"virtualbox", "docker"} {
		if err := registry.RegisterProvider(core.ProviderDescriptor{
			Name:   name,
			Usable: func(context.Context) error { panic("completion asked a provider") },
			New: func(core.MachineContext) (core.Provider, error) {
				panic("completion made a provider")
			},
			SnapshotNames: snapshotNames[name],
		}); err != nil {
			panic(err)
		}
	}
	return Sources{
		Commands: table, Registry: registry,
		Plugins: pluginstore.New(pluginstore.Options{Platform: p, Runner: &processtest.Fake{}}),
	}
}

// fixture is a home directory with nothing in it, and PowerShell where test
// says.
type fixture struct {
	home   string
	env    map[string]string
	runner *processtest.Fake
	ui     *uitest.Recorder
	stdout bytes.Buffer
	hang   chan struct{} // finding the working directory waits for it, unless nil
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	home := t.TempDir()
	return &fixture{
		home:   home,
		env:    map[string]string{"HOME": home},
		runner: &processtest.Fake{Paths: map[string]string{}, Responses: map[string]processtest.Response{}},
	}
}

// powershell makes program answer the profile query with a profile in the home.
func (f *fixture) powershell(program, profile, policy string) {
	f.runner.Paths[program] = program
	line := program + " -NoLogo -NoProfile -NonInteractive -Command " + powershellQuery
	f.runner.Responses[line] = processtest.Response{Stdout: profile + "\r\n" + policy + "\r\n"}
}

func (f *fixture) run(t *testing.T, args ...string) int {
	t.Helper()
	f.ui = &uitest.Recorder{}
	f.stdout.Reset()
	host := platform.Platform{
		OS:          "linux",
		LookupEnv:   func(k string) (string, bool) { v, ok := f.env[k]; return v, ok },
		UserHomeDir: func() (string, error) { return f.home, nil },
		Getwd: func() (string, error) {
			if f.hang != nil {
				<-f.hang
			}
			return f.home, nil
		},
	}
	inv := cli.Invocation{UI: f.ui, Platform: host, Runner: f.runner, Stdout: &f.stdout, Scrubber: &secrets.Scrubber{}}
	app := cli.NewApp(Command(sources(host)))
	g, rest, err := cli.ParseGlobal(append([]string{"autocomplete"}, args...))
	if err != nil {
		t.Fatal(err)
	}
	return app.Run(context.Background(), g, rest, inv)
}

func (f *fixture) write(t *testing.T, rel, content string) string {
	t.Helper()
	path := filepath.Join(f.home, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Each global flag that is offered is one that the command line takes.
func TestGlobalFlagsAreGlobal(t *testing.T) {
	for _, f := range globalFlags {
		args := []string{f.word}
		if f.word == logFileFlag {
			args = append(args, "x.log")
		}
		g, rest, err := cli.ParseGlobal(args)
		if err != nil || len(rest) != 0 || g == (cli.Globals{}) {
			t.Errorf("%s: globals %+v, rest %q, err %v", f.word, g, rest, err)
		}
	}
}

// Nothing that is not understood may succeed.
func TestBadUsage(t *testing.T) {
	for _, args := range [][]string{
		{}, {"nope"}, {"--nope"}, {"install", "--nope"}, {"install", "bash"},
		{"uninstall", "--nope"}, {"uninstall", "zsh"},
		{"script"}, {"script", "nope"}, {"script", "bash", "zsh"}, {"script", "--bash"},
		{"complete"}, {"complete", "nope", "--", ""}, {"complete", "bash", "x"},
		{"complete", "powershell", "not base64!"},
	} {
		f := newFixture(t)
		f.write(t, ".bashrc", "a\n")
		if status := f.run(t, args...); status != 1 {
			t.Errorf("%q: status = %d, want 1", args, status)
		}
		if f.ui.Text("error") == "" {
			t.Errorf("%q: no error shown", args)
		}
		if got := read(t, filepath.Join(f.home, ".bashrc")); got != "a\n" {
			t.Errorf("%q changed the profile: %q", args, got)
		}
	}
}

func TestHelp(t *testing.T) {
	for _, args := range [][]string{{"-h"}, {"install", "-h"}, {"uninstall", "--help"}, {"script", "-h"}} {
		f := newFixture(t)
		if status := f.run(t, args...); status != 0 {
			t.Errorf("%q: status = %d", args, status)
		}
		if !strings.Contains(f.ui.Text(), "Usage: vgo autocomplete") {
			t.Errorf("%q: no usage in %q", args, f.ui.Text())
		}
	}
	f := newFixture(t)
	f.run(t, "uninstall", "-h")
	if !strings.Contains(f.ui.Text(), "Remove bash autocomplete") {
		t.Errorf("uninstall help: %q", f.ui.Text())
	}
}

// Install twice, then uninstall twice: the second of each changes nothing and
// the profile ends as it began, byte for byte.
func TestInstallUninstallIdempotent(t *testing.T) {
	for _, original := range []string{"", "export A=1", "export A=1\n", "a\r\nb\r\n", "a\n\n\n"} {
		f := newFixture(t)
		f.powershell("pwsh", filepath.Join(f.home, "Documents", "PowerShell", "profile.ps1"), "RemoteSigned")
		profiles := []string{
			f.write(t, ".bashrc", original),
			f.write(t, ".zshrc", original),
			f.write(t, filepath.Join(".config", "fish", "config.fish"), original),
			f.write(t, filepath.Join("Documents", "PowerShell", "profile.ps1"), original),
		}

		if status := f.run(t, "install"); status != 0 {
			t.Fatalf("%q: install status = %d: %s", original, status, f.ui.Text())
		}
		first := make([]string, len(profiles))
		for i, p := range profiles {
			first[i] = read(t, p)
			if strings.Count(first[i], startMarker) != 1 || !strings.HasPrefix(first[i], original) {
				t.Errorf("%q: %s after install:\n%s", original, p, first[i])
			}
		}
		if status := f.run(t, "install"); status != 0 || !strings.Contains(f.ui.Text(), "already installed") {
			t.Errorf("%q: second install status = %d: %s", original, status, f.ui.Text())
		}
		for i, p := range profiles {
			if got := read(t, p); got != first[i] {
				t.Errorf("%q: the second install changed %s", original, p)
			}
		}

		for range 2 {
			if status := f.run(t, "uninstall"); status != 0 {
				t.Fatalf("%q: uninstall status = %d: %s", original, status, f.ui.Text())
			}
			for _, p := range profiles {
				if got := read(t, p); got != original {
					t.Errorf("%q: %s after uninstall is %q", original, p, got)
				}
			}
		}
		if !strings.Contains(f.ui.Text(), "not installed") {
			t.Errorf("%q: second uninstall said %q", original, f.ui.Text())
		}
	}
}

func TestInstallWritesWhatTheShellRuns(t *testing.T) {
	f := newFixture(t)
	profile := f.write(t, ".bashrc", "")
	if status := f.run(t, "install", "--bash"); status != 0 {
		t.Fatalf("status = %d: %s", status, f.ui.Text())
	}
	want := "\n" + startMarker + "\n" +
		`if command -v vgo >/dev/null 2>&1; then eval "$(vgo autocomplete script bash)"; fi` +
		"\n" + endMarker + "\n"
	if got := read(t, profile); got != want {
		t.Errorf("profile:\n%s\nwant:\n%s", got, want)
	}
	if !strings.Contains(f.ui.Text(), "Autocomplete installed at paths:\n- "+profile) {
		t.Errorf("output: %q", f.ui.Text())
	}
	if !strings.Contains(f.ui.Text("warn"), "not on your PATH") {
		t.Errorf("no PATH warning: %q", f.ui.Text())
	}
}

// Without flags, only profiles that exist are changed; with none, that fails.
func TestInstallWithoutProfiles(t *testing.T) {
	f := newFixture(t)
	if status := f.run(t, "install"); status != 1 {
		t.Errorf("status = %d, want 1", status)
	}
	if !strings.Contains(f.ui.Text("error"), "Autocomplete not installed") {
		t.Errorf("error: %q", f.ui.Text())
	}
	entries, err := os.ReadDir(f.home)
	if err != nil || len(entries) != 0 {
		t.Errorf("the home has %v (%v)", entries, err)
	}
}

// A named shell gets a profile, where its own variables say.
func TestNamedShellCreatesProfile(t *testing.T) {
	f := newFixture(t)
	f.env["ZDOTDIR"] = filepath.Join(f.home, "zdot")
	f.env["XDG_CONFIG_HOME"] = filepath.Join(f.home, "xdg")
	if status := f.run(t, "install", "-z", "--fish"); status != 0 {
		t.Fatalf("status = %d: %s", status, f.ui.Text())
	}
	for _, p := range []string{filepath.Join(f.home, "zdot", ".zshrc"), filepath.Join(f.home, "xdg", "fish", "config.fish")} {
		if !strings.Contains(read(t, p), startMarker) {
			t.Errorf("%s has no block", p)
		}
	}
	if exists(filepath.Join(f.home, ".bashrc")) || exists(filepath.Join(f.home, ".zshrc")) {
		t.Error("a shell that was not named got a profile")
	}
}

// bash takes .bashrc, else .bash_profile, and keeps a block where it is.
func TestBashProfileChoice(t *testing.T) {
	f := newFixture(t)
	profile := f.write(t, ".bash_profile", "p\n")
	if status := f.run(t, "install", "--bash"); status != 0 {
		t.Fatalf("status = %d: %s", status, f.ui.Text())
	}
	rc := f.write(t, ".bashrc", "r\n")
	if status := f.run(t, "install", "--bash"); status != 0 || !strings.Contains(f.ui.Text(), "already") {
		t.Fatalf("status = %d: %s", status, f.ui.Text())
	}
	if read(t, rc) != "r\n" || !strings.Contains(read(t, profile), startMarker) {
		t.Error("the block moved to .bashrc")
	}
	if status := f.run(t, "uninstall", "-b"); status != 0 || read(t, profile) != "p\n" {
		t.Errorf("uninstall: %d, %q", status, read(t, profile))
	}
}

// An older block is replaced in place; lines after it stay.
func TestOldBlockReplaced(t *testing.T) {
	f := newFixture(t)
	profile := f.write(t, ".zshrc", "a\n"+block("old line")+"b\n")
	if status := f.run(t, "install"); status != 0 {
		t.Fatalf("status = %d: %s", status, f.ui.Text())
	}
	want := "a\n" + block(shells[1].body) + "b\n"
	if got := read(t, profile); got != want {
		t.Errorf("profile:\n%s\nwant:\n%s", got, want)
	}
	if status := f.run(t, "uninstall"); status != 0 || read(t, profile) != "a\nb\n" {
		t.Errorf("uninstall: %d, %q", status, read(t, profile))
	}
}

// A block changed by hand is left alone, and so is Vagrant's own block.
func TestProfileChangedByHand(t *testing.T) {
	vagrant := "\n# >>>> Vagrant command completion (start)\n. /opt/vagrant/completion.sh\n" +
		"# <<<<  Vagrant command completion (end)\n"
	for _, content := range []string{
		"a\n" + startMarker + "\nx\n",
		"a\n" + endMarker + "\n",
		block("x") + block("y"),
	} {
		f := newFixture(t)
		profile := f.write(t, ".bashrc", content)
		for _, sub := range []string{"install", "uninstall"} {
			if status := f.run(t, sub); status != 1 {
				t.Errorf("%s %q: status = %d, want 1", sub, content, status)
			}
			if read(t, profile) != content {
				t.Errorf("%s changed %q", sub, content)
			}
		}
	}

	f := newFixture(t)
	profile := f.write(t, ".bashrc", vagrant)
	f.run(t, "install")
	if got := read(t, profile); !strings.HasPrefix(got, vagrant) || !strings.Contains(got, startMarker) {
		t.Errorf("after install: %q", got)
	}
	f.run(t, "uninstall")
	if got := read(t, profile); got != vagrant {
		t.Errorf("Vagrant's block was changed: %q", got)
	}
}

func TestProfileLinkFollowed(t *testing.T) {
	f := newFixture(t)
	linked := f.write(t, filepath.Join("dotfiles", "bashrc"), "a\n")
	link := filepath.Join(f.home, ".bashrc")
	if err := os.Symlink(linked, link); err != nil {
		t.Skip("cannot make a link here:", err)
	}
	f.run(t, "install")
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced by a file")
	}
	if !strings.Contains(read(t, linked), startMarker) {
		t.Error("the linked file has no block")
	}
	f.run(t, "uninstall")
	if read(t, linked) != "a\n" {
		t.Errorf("after uninstall: %q", read(t, linked))
	}
}

func TestPowerShell(t *testing.T) {
	t.Run("both", func(t *testing.T) {
		f := newFixture(t)
		seven := filepath.Join(f.home, "OneDrive", "Documents", "PowerShell", "profile.ps1")
		five := filepath.Join(f.home, "OneDrive", "Documents", "WindowsPowerShell", "profile.ps1")
		f.powershell("pwsh", seven, "RemoteSigned")
		f.powershell("powershell", five, "Restricted")
		if status := f.run(t, "install", "--powershell"); status != 0 {
			t.Fatalf("status = %d: %s", status, f.ui.Text())
		}
		if !strings.Contains(read(t, seven), shells[3].body) {
			t.Error("PowerShell 7 has no block")
		}
		if exists(five) {
			t.Error("a profile was made for a PowerShell that does not run it")
		}
		if !strings.Contains(f.ui.Text("warn"), "execution policy is Restricted") {
			t.Errorf("no policy warning: %q", f.ui.Text())
		}
		for _, c := range f.runner.Calls() {
			if len(c.Env) != 1 || c.Env[0] != "PSModulePath=" {
				t.Errorf("%s runs with %q", c.Path, c.Env)
			}
		}
	})
	t.Run("blocked", func(t *testing.T) {
		f := newFixture(t)
		f.powershell("powershell", filepath.Join(f.home, "profile.ps1"), "AllSigned")
		if status := f.run(t, "install", "--powershell"); status != 1 {
			t.Errorf("status = %d, want 1", status)
		}
		if !strings.Contains(f.ui.Text("error"), "not installed for: powershell") {
			t.Errorf("error: %q", f.ui.Text())
		}
	})
	t.Run("missing", func(t *testing.T) {
		f := newFixture(t)
		if status := f.run(t, "install", "--powershell"); status != 1 {
			t.Errorf("status = %d, want 1", status)
		}
		if !strings.Contains(f.ui.Text("error"), "PowerShell was not found") {
			t.Errorf("error: %q", f.ui.Text())
		}
	})
	t.Run("bad answer", func(t *testing.T) {
		f := newFixture(t)
		f.powershell("pwsh", "relative.ps1", "RemoteSigned")
		if status := f.run(t, "install", "--powershell"); status != 1 {
			t.Errorf("status = %d, want 1", status)
		}
		if !strings.Contains(f.ui.Text("error"), "not a full path") {
			t.Errorf("error: %q", f.ui.Text())
		}
	})
}

package autocomplete

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/internal/pluginstore"
	"github.com/NoobforAl/vgo/internal/state"
)

// answerFor runs the helper as the script of zsh does and returns the words.
func (f *fixture) answerFor(t *testing.T, words ...string) string {
	t.Helper()
	if status := f.run(t, append([]string{"complete", "zsh", "--"}, words...)...); status != 0 {
		t.Fatalf("%q: status = %d: %s", words, status, f.ui.Text())
	}
	if f.ui.Text() != "" {
		t.Errorf("%q printed %q", words, f.ui.Text())
	}
	var out []string
	for l := range strings.Lines(f.stdout.String()) {
		word, _, found := strings.Cut(strings.TrimSuffix(l, "\n"), "\t")
		if !found {
			word = "<" + word + ">"
		}
		out = append(out, word)
	}
	return strings.Join(out, " ")
}

const sampleProject = `machine "web" {}
machine "db one" {}
push "live" {
  strategy = "local-exec"
  inline   = "touch ran"
}
`

// box installs an empty box.
func (f *fixture) box(t *testing.T, name, version, provider string) {
	t.Helper()
	dir := strings.ReplaceAll(name, "/", "-VAGRANTSLASH-")
	f.write(t, filepath.Join("vgo", "boxes", dir, version, "amd64", provider, "metadata.json"), `{"provider":"`+provider+`"}`)
}

// global is what follows the options of a command.
func global() string {
	var words []string
	for _, i := range globalFlags {
		words = append(words, i.word)
	}
	return strings.Join(words, " ")
}

func TestComplete(t *testing.T) {
	f := newFixture(t)
	f.env["VGO_HOME"] = filepath.Join(f.home, "vgo")
	f.write(t, filepath.Join("vgo", state.MarkerName), "")
	f.write(t, "Vagrantfile.hcl", sampleProject)
	f.box(t, "acme/base", "1.0.0", "virtualbox")
	f.box(t, "acme/base", "2.0.0", "docker")
	f.box(t, "other", "3", "docker")
	f.write(t, filepath.Join("vgo", "plugins", "hello", "hello"), "not a program")
	record, err := json.Marshal(map[string]any{
		"protocol": pluginproto.Version, "name": "hello", "version": "1", "program": "hello",
		"commands": []map[string]string{{"name": "hello"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, filepath.Join("vgo", "plugins", "hello", pluginstore.RecordName), string(record))

	commands := "_"
	for _, tt := range []struct{ line, want string }{
		{"", commands}, {"help ", commands}, {"-- ", commands}, {"--log-file up ", commands},
		{"--log-file ", "<files>"},
		{"up ", "web db one"},
		{"up web ", "db one"},
		{"up -", "--no-parallel --parallel --provider " + global()},
		{"up --provider ", "virtualbox docker"},
		{"up --provider docker ", "web db one"},
		{"up --provider=docker ", "web db one"},
		{"up --provider=", "--provider=virtualbox --provider=docker"},
		{"up --parallel ", "web db one"},
		{"up --log-file x ", "web db one"},
		{"ssh ", "web db one"},
		{"ssh web ", ""},
		{"ssh -c ", ""},
		{"ssh -c ls ", "web db one"},
		{"ssh -pc ls ", "web db one"},
		{"ssh -cls ", "web db one"},
		{"ssh web -- ", "<files>"},
		{"ssh web -- -", "<files>"},
		{"box ", "add list outdated prune remove repackage update"},
		{"box re", "add list outdated prune remove repackage update"}, // the shell chooses
		{"box add ", "<files>"},
		{"box add --cacert ", "<files>"},
		{"box add --checksum-type ", "md5 sha1 sha256 sha384 sha512"},
		{"box add -", "--architecture --cacert --checksum-type --force --provider " + global()},
		{"box -", global()},
		{"box remove ", "acme/base other"},
		{"box remove -a x ", "acme/base other"},
		{"box repackage ", "acme/base other"},
		{"box repackage acme/base ", "docker virtualbox"},
		{"box repackage acme/base docker ", "2.0.0"},
		{"box repackage acme/base docker 2.0.0 ", ""},
		{"box nope ", "<files>"},
		{"plugin create --type ", "command provisioner provider synced-folder"},
		{"plugins create --type ", "command provisioner provider synced-folder"},
		{"plugin uninstall ", "hello"},
		{"push ", "live"},
		{"verify file -", "--checksum " + global()},
		{"verify state -", global()},
		{"autocomplete script ", "bash zsh fish powershell"},
		{"autocomplete install --", "--bash --fish --powershell --zsh " + global()},
		{"fromplugin ", "<files>"},
		{"fromplugin -", global()},
		{"myalias ", "<files>"},
	} {
		words := strings.Split(tt.line, " ")
		got := f.answerFor(t, words...)
		if tt.want == commands {
			for _, name := range []string{"box", "help", "plugin", "plugins", "fromplugin", "up"} {
				if !slices.Contains(strings.Fields(got), name) {
					t.Errorf("%q does not offer %s: %q", tt.line, name, got)
				}
			}
			// Unsupported, not there yet, and hidden.
			for _, name := range []string{"cloud", "rdp", "_hidden"} {
				if slices.Contains(strings.Fields(got), name) {
					t.Errorf("%q offers %s", tt.line, name)
				}
			}
		} else if got != tt.want {
			t.Errorf("%q offers %q, want %q", tt.line, got, tt.want)
		}
	}
	if exists(filepath.Join(f.home, "ran")) || exists(filepath.Join(f.home, ".vgo")) {
		t.Error("completion changed the project")
	}
	if calls := f.runner.Calls(); len(calls) != 0 {
		t.Errorf("completion ran %v", calls)
	}
}

func TestCompleteSnapshots(t *testing.T) {
	f := newFixture(t)
	f.write(t, "Vagrantfile.hcl", sampleProject)
	id := func(machine, provider, id string) {
		t.Helper()
		f.write(t, filepath.Join(".vgo", state.MarkerName), "")
		f.write(t, filepath.Join(".vgo", "machines", machine, provider, "id"), id)
	}
	check := func(want string, words ...string) {
		t.Helper()
		words = append([]string{"snapshot"}, words...)
		if got := f.answerFor(t, words...); got != want {
			t.Errorf("%q offers %q, want %q", words, got, want)
		}
	}
	check("web db one", "restore", "")
	check("", "restore", "web", "")

	id("web", "virtualbox", "id-web")
	// The other machine does not have them.
	check("web db one", "restore", "")
	check("base with space only web", "restore", "web", "")
	check("base with space only web", "delete", "web", "")
	check("base with space only web", "restore", "--no-start", "web", "")
	check("", "restore", "db one", "")
	check("", "restore", "base", "")
	check("", "restore", "web", "base", "")

	id("db one", "virtualbox", "id-db")
	check("web db one base with space", "restore", "")
	check("with space base only db", "delete", "db one", "")
	// A new snapshot needs a new name.
	check("web db one", "save", "")
	check("", "save", "web", "")

	// Docker has no files to read them from.
	f = newFixture(t)
	f.write(t, "Vagrantfile.hcl", sampleProject)
	id("web", "docker", "id-web")
	check("", "restore", "web", "")
}

// Without a project, or with a broken one, there is no answer and no error.
func TestCompleteWithoutProject(t *testing.T) {
	for _, content := range []string{"", `machine "web" {`, `machine "web" { nope = 1 }`, "\x00\xff"} {
		f := newFixture(t)
		if content != "" {
			f.write(t, "Vagrantfile.hcl", content)
		}
		before, _ := os.ReadDir(f.home)
		for _, line := range [][]string{{"up", ""}, {"push", ""}, {"box", "remove", ""}, {"plugin", "uninstall", ""}} {
			f.run(t, append([]string{"complete", "bash", "--"}, line...)...)
			if f.stdout.Len() != 0 || f.ui.Text() != "" {
				t.Errorf("%q, %q: printed %q %q", content, line, f.stdout.String(), f.ui.Text())
			}
		}
		if after, _ := os.ReadDir(f.home); len(after) != len(before) {
			t.Errorf("%q: completion made files", content)
		}
	}
}

// Names that cannot be one line, that a terminal obeys, that hold a secret, or
// that vgo takes for an option are left out. The others come as they are.
func TestCompleteHostileNames(t *testing.T) {
	f := newFixture(t)
	f.write(t, "Vagrantfile.hcl", `
vagrant { sensitive = ["s3cret"] }
machine "$(touch x)" {}
machine "a\nb" {}
machine "a\tb" {}
machine "\u001b[2J" {}
machine "\u202egnp" {}
machine "\u009b2J" {}
machine "--force" {}
machine "my s3cret" {}
machine "naïve ☃" {}
`)
	if got, want := f.answerFor(t, "up", ""), "$(touch x) naïve ☃"; got != want {
		t.Errorf("offers %q, want %q", got, want)
	}
	f.run(t, "complete", "zsh", "--", "")
	if strings.ContainsAny(f.stdout.String(), "\x1b\r") || !strings.Contains(f.stdout.String(), "destroy\ta synopsis with [31m control characters\n") {
		t.Errorf("descriptions are not cleaned: %q", f.stdout.String())
	}

	f.write(t, "Vagrantfile.hcl", `machine "~root" {}`+"\n"+`machine "a~" {}`)
	f.run(t, "complete", "fish", "--", "up", "")
	if got := f.stdout.String(); got != "a~\tmachine\n" {
		t.Errorf("fish gets %q", got)
	}
	f.write(t, "Vagrantfile.hcl", `machine "naïve ☃" {}`)

	encoded := base64.StdEncoding.EncodeToString([]byte("up\x00NA"))
	f.run(t, "complete", "powershell", encoded)
	if got, want := f.stdout.String(), `{"w":"na\u00efve \u2603","d":"machine"}`+"\n"; got != want {
		t.Errorf("PowerShell gets %q, want %q", got, want)
	}
}

func TestCompleteBashFilters(t *testing.T) {
	f := newFixture(t)
	f.write(t, "Vagrantfile.hcl", sampleProject)
	for current, want := range map[string]string{
		`d`: "db one\tmachine\n", `db\ o`: "db one\tmachine\n", `'db o`: "db one\tmachine\n", `"db`: "db one\tmachine\n",
		`D`: "", `x`: "",
	} {
		f.run(t, "complete", "bash", "--", "up", current)
		if got := f.stdout.String(); got != want {
			t.Errorf("%s: %q, want %q", current, got, want)
		}
	}
}

func TestUnquote(t *testing.T) {
	for in, want := range map[string]string{
		``: ``, `a\ b`: `a b`, `'a\b'`: `a\b`, `"a\b\"\$"`: `a\b"$`, `"it's"`: `it's`, `a'b "c'd`: `ab "cd`,
		`$(x)`: `$(x)`, `'open`: `open`, `end\`: `end`,
	} {
		if got := unquote(in); got != want {
			t.Errorf("%s gives %s, want %s", in, got, want)
		}
	}
}

// A project on a drive that does not answer must not block the shell.
func TestCompleteGivesUp(t *testing.T) {
	f := newFixture(t)
	hang := make(chan struct{})
	defer close(hang)
	f.hang = hang
	if got := f.answerFor(t, "up", ""); got != "" {
		t.Errorf("offers %q", got)
	}
}

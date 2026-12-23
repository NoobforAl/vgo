package autocomplete

import (
	"context"
	"encoding/base64"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

// asVgo makes this test program behave as "vgo autocomplete ...", for the
// scripts under test to call.
const asVgo = "VGO_TEST_AS_VGO"

func TestMain(m *testing.M) {
	if os.Getenv(asVgo) == "" {
		os.Exit(m.Run())
	}
	host := platform.Host()
	g, args, err := cli.ParseGlobal(os.Args[1:])
	if err != nil {
		os.Exit(1)
	}
	os.Exit(cli.NewApp(Command(sources(host))).Run(context.Background(), g, args, cli.Invocation{
		UI: &uitest.Recorder{}, Platform: host, Stdout: os.Stdout, Scrubber: &secrets.Scrubber{},
	}))
}

// The project that the shells complete in. Every name is a trap for a shell.
var hostile = []string{
	`d1 $(touch pwned)`, "d2 `touch pwned`", `d3 'q' "d" \b`, `d4;touch pwned`, `d5 | touch pwned`,
	`d6 ’; touch pwned; ’`, `d7 $HOME ~ * !! #`, `$(touch pwned)`, "`touch pwned`", `~`, `;touch pwned`,
	`'; touch pwned; '`, `"; touch pwned; "`, `’; touch pwned; ’`,
}

func hostileProject() string {
	var out strings.Builder
	for _, name := range hostile {
		out.WriteString("machine " + strconv.Quote(strings.ReplaceAll(name, "${", "$${")) + " {}\n")
	}
	return out.String()
}

// runShell runs a real shell, which a computer may not have, in a project and
// with vgo on its PATH.
func runShell(t *testing.T, program, stdin string, args ...string) string {
	t.Helper()
	path, err := exec.LookPath(program)
	if err != nil {
		t.Skip(program, "is not installed")
	}
	dir := t.TempDir()
	bin, projectDir := filepath.Join(dir, "bin"), filepath.Join(dir, "project")
	for _, d := range []string{bin, projectDir} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(projectDir, "Vagrantfile.hcl"), []byte(hostileProject()), 0o600); err != nil {
		t.Fatal(err)
	}
	copySelf(t, filepath.Join(bin, "vgo"))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = projectDir
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = append(os.Environ(), asVgo+"=1", "VGO_HOME="+filepath.Join(dir, "home"),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s: %v\n%s%s", program, err, out, stderr.String())
	}
	if entries, err := os.ReadDir(projectDir); err != nil || len(entries) != 1 {
		t.Errorf("the project has %v (%v): a name was run", entries, err)
	}
	return strings.ReplaceAll(string(out), "\r\n", "\n")
}

func copySelf(t *testing.T, to string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		to += ".exe"
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

// lines are command lines, the word being completed last, and what the script
// must offer for them, as the shell reads it back.
var lines = []struct{ line, want string }{
	{"vgo pl", "plugin|plugins"},
	{"vgo autocomplete ", "install|script|uninstall"},
	{"vgo --debug autocomplete in", "install"},
	{"vgo autocomplete install --p", "--powershell"},
	{"vgo --log-file x.log he", "help"},
	{"vgo box --no-p", "--no-progress"},
	{"vgo help b", "box"},
	{"vgo.exe autocomplete script z", "zsh"},
	{"vgo box re", "remove|repackage"},
	{"vgo box add --prov", "--provider"},
	{"vgo box add --provider v", "virtualbox"},
	{"vgo up d1", hostile[0]},
	{"vgo up d2", hostile[1]},
	{"vgo up d3", hostile[2]},
	{"vgo up d4", hostile[3]},
	{"vgo up d5", hostile[4]},
	{"vgo up d6", hostile[5]},
	{"vgo up d7", hostile[6]},
	{"vgo up --provider docker d4", hostile[3]},
	{"vgo up 'd1 ", hostile[0]},
}

func check(t *testing.T, out string) {
	t.Helper()
	got := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(got) != len(lines)+1 {
		t.Fatalf("%d answers for %d lines:\n%s", len(got), len(lines), out)
	}
	for i, l := range lines {
		if got[i] != l.want {
			t.Errorf("%q offers %q, want %q", l.line, got[i], l.want)
		}
	}
	// The last is "vgo up ", which offers every name.
	if all := strings.Join(hostile, "|"); got[len(lines)] != all {
		t.Errorf("the names are %q, want %q", got[len(lines)], all)
	}
}

func TestBashScriptRuns(t *testing.T) {
	var b strings.Builder
	b.WriteString(bashScript)
	// The words are split as bash does it, and each answer is read back by eval,
	// as if it stood on the command line.
	b.WriteString(`try() {
    COMP_LINE=$1 COMP_POINT=${#1} COMP_WORDS=() COMPREPLY=()
    shift
    COMP_WORDS=("$@")
    COMP_CWORD=$(($# - 1))
    _vgo
    local out= r w
    for r in "${COMPREPLY[@]}"; do
        case ${COMP_WORDS[COMP_CWORD]} in \'*) r="'$r'" ;; esac
        eval "w=$r"
        out=${out:+$out|}$w
    done
    printf '%s\n' "$out"
}
`)
	for _, l := range lines {
		words := strings.Split(l.line, " ")
		if at := strings.Index(l.line, "'"); at >= 0 {
			words = append(strings.Fields(l.line[:at]), l.line[at:])
		}
		b.WriteString("try " + shQuote(l.line))
		for _, w := range words {
			b.WriteString(" " + shQuote(w))
		}
		b.WriteString("\n")
	}
	b.WriteString("try 'vgo up ' vgo up ''\n")
	program := "bash"
	if runtime.GOOS == "windows" {
		program = windowsBash(t)
	}
	check(t, runShell(t, program, b.String(), "--norc", "-s"))
}

// windowsBash finds the bash of Git or MSYS2. Windows has one of its own, which
// starts WSL.
func windowsBash(t *testing.T) string {
	t.Helper()
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		lower := strings.ToLower(dir)
		if strings.Contains(lower, `\system32`) || strings.Contains(lower, `\windowsapps`) {
			continue
		}
		path := filepath.Join(dir, "bash.exe")
		if _, err := os.Stat(path); err == nil && filepath.IsAbs(path) {
			return path
		}
	}
	t.Skip("bash is not installed")
	return ""
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func TestPowerShellScriptRuns(t *testing.T) {
	var b strings.Builder
	b.WriteString("$ProgressPreference = 'SilentlyContinue'\n[Console]::OutputEncoding = [Text.Encoding]::UTF8\n")
	b.WriteString(powershellScript)
	// Each answer is put on the command line and read back as an argument.
	b.WriteString(`function Read-Back { $args[0] }
function Try-Line($line) {
    $found = TabExpansion2 -inputScript $line -cursorColumn $line.Length
    $words = foreach ($m in $found.CompletionMatches) {
        if ($m.ResultType -in 'ProviderItem', 'ProviderContainer') { continue }
        if ($m.CompletionText.StartsWith('--')) { $m.CompletionText; continue }
        Invoke-Expression ('Read-Back ' + $m.CompletionText)
    }
    [Console]::WriteLine($words -join '|')
}
`)
	for _, l := range lines {
		b.WriteString("Try-Line " + psQuote(l.line) + "\n")
	}
	b.WriteString("Try-Line 'vgo up '\n")
	script := filepath.Join(t.TempDir(), "test.ps1")
	// Windows PowerShell reads a file as UTF-8 only with a byte order mark.
	if err := os.WriteFile(script, []byte("\ufeff"+b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	units := utf16.Encode([]rune(". ([ScriptBlock]::Create([IO.File]::ReadAllText(" + psQuote(script) + ")))"))
	raw := make([]byte, 2*len(units))
	for i, u := range units {
		raw[2*i], raw[2*i+1] = byte(u), byte(u>>8)
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	for _, program := range []string{"pwsh", "powershell"} {
		t.Run(program, func(t *testing.T) {
			check(t, runShell(t, program, "", "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", encoded))
		})
	}
}

// psQuote quotes s for PowerShell, which takes curly quotes for straight ones.
func psQuote(s string) string {
	return "'" + strings.NewReplacer("'", "''", "’", "’’").Replace(s) + "'"
}

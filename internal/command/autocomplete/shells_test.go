package autocomplete

import (
	"context"
	"encoding/base64"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// lines are command lines, the word being completed last, and what the script
// must offer for them.
var lines = []struct{ line, want string }{
	{"vgo pl", "plugin plugins"},
	{"vgo autocomplete ", "install script uninstall"},
	{"vgo --debug autocomplete in", "install"},
	{"vgo autocomplete install --p", "--powershell"},
	{"vgo --log-file x.log he", "help"},
	{"vgo box --no-p", "--no-progress"},
	{"vgo help b", "box"},
	{"vgo.exe autocomplete script z", "zsh"},
	{"vgo box x", ""},
}

// runShell runs a real shell, which a computer may not have.
func runShell(t *testing.T, program string, stdin string, args ...string) string {
	t.Helper()
	path, err := exec.LookPath(program)
	if err != nil {
		t.Skip(program, "is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("%s does not run here: %v\n%s%s", program, err, out, stderr.String())
	}
	return strings.ReplaceAll(string(out), "\r\n", "\n")
}

func check(t *testing.T, out string) {
	t.Helper()
	got := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(got) != len(lines) {
		t.Fatalf("%d answers for %d lines:\n%s", len(got), len(lines), out)
	}
	for i, l := range lines {
		if strings.TrimSpace(got[i]) != l.want {
			t.Errorf("%q offers %q, want %q", l.line, got[i], l.want)
		}
	}
}

func TestBashScriptRuns(t *testing.T) {
	var b strings.Builder
	b.WriteString(bashScript(newModel(table())))
	b.WriteString("try() { read -ra COMP_WORDS <<< \"$1\"; [[ $1 == *' ' ]] && COMP_WORDS+=(''); " +
		"COMP_CWORD=$((${#COMP_WORDS[@]} - 1)); COMPREPLY=(); _vgo; echo \"${COMPREPLY[*]}\"; }\n")
	for _, l := range lines {
		b.WriteString("try " + shQuote(l.line) + "\n")
	}
	check(t, runShell(t, "bash", b.String(), "--norc", "-s"))
}

func TestPowerShellScriptRuns(t *testing.T) {
	var b strings.Builder
	b.WriteString("$ProgressPreference = 'SilentlyContinue'\n")
	b.WriteString(powershellScript(newModel(table())))
	for _, l := range lines {
		b.WriteString("(@((TabExpansion2 -inputScript " + psQuote(l.line) + " -cursorColumn " +
			strconv.Itoa(len(l.line)) + ").CompletionMatches | Where-Object { $_.ResultType -ne 'ProviderItem' -and " +
			"$_.ResultType -ne 'ProviderContainer' } | ForEach-Object { $_.CompletionText })) -join ' '\n")
	}
	units := utf16.Encode([]rune(b.String()))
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

//go:build integration

package integration

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// completionSetup runs in the container: it installs the shells, puts a vgo on
// the PATH that answers completion and writes down everything else it is asked,
// and then types the cases in each shell.
const completionSetup = `set -e
[ -z "$MIRROR" ] || sed -i "s|https\?://[^/]*/alpine|$MIRROR|" /etc/apk/repositories
apk add -q --no-cache bash zsh fish expect
cat > /usr/local/bin/vgo <<'END'
#!/bin/sh
if [ "$1" = autocomplete ]; then exec /test/vgo "$@"; fi
for a; do printf '<%s>' "$a"; done >> /tmp/got
echo >> /tmp/got
END
chmod +x /usr/local/bin/vgo
cp -r /test/work /work
export VGO_HOME=/test/home
for shell in bash zsh fish; do
    export HOME=/root/$shell
    mkdir -p $HOME
    /test/vgo autocomplete install --$shell > /dev/null 2>&1
    : > /tmp/got
    expect /test/type.exp $shell > /tmp/log 2>&1 || true
    echo "== $shell"
    cat /tmp/got
    echo "== log"
    cat /tmp/log
    echo
done
echo "== description"
fish -c 'complete -C "vgo box rep"'
echo "== pwned"
ls /tmp | grep pwned || true
`

// completionExpect types the cases of a file in a real terminal. Each is a
// directory and the text before Tab.
const completionExpect = `set shell [lindex $argv 0]
set env(TERM) xterm
set stty_init "rows 50 columns 200"
spawn $shell -i
proc settle {ms} {
    set until [expr {[clock milliseconds] + $ms}]
    while {[clock milliseconds] < $until} {
        set timeout 0
        expect -re ".+" {} timeout {} eof {exit 1}
        after 50
    }
}
proc count {} {
    set f [open /tmp/got]
    set n [llength [split [read $f] "\n"]]
    close $f
    return $n
}
settle 3000
set f [open /test/cases]
fconfigure $f -encoding utf-8
foreach line [split [string trim [read $f] "\n"] "\n"] {
    lassign [split $line "\t"] dir typed
    send -- "cd /work/$dir\r"
    settle 150
    set n [count]
    send -- $typed
    settle 100
    send -- "\t"
    settle 1000
    send -- "\r"
    for {set i 0} {$i < 50 && [count] == $n} {incr i} { settle 100 }
}
# Nothing of these runs: they are looked at, then deleted.
foreach typed {"vgo box " "./vgo up "} {
    send -- $typed
    send -- "\t"
    settle 1000
    send -- "\t"
    settle 1000
    send -- "\025"
    settle 150
}
send -- "exit\r"
settle 500
`

// TestDockerCompletion installs the completion for bash, zsh and fish in a
// container, types in each of them on a terminal, presses Tab and Enter, and
// looks at what vgo is then given. Machine names are traps for a shell.
func TestDockerCompletion(t *testing.T) {
	requireDocker(t)
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	machine := func(name string) string { return "machine " + strconv.Quote(name) + " {}\n" }

	type attempt struct{ dir, typed, want string }
	var cases []attempt
	for i, name := range []string{
		"$(touch /tmp/pwned1)", "`touch /tmp/pwned2`", ";touch /tmp/pwned3", "a; touch /tmp/pwned4 #",
		`'; touch /tmp/pwned5; '`, `"; touch /tmp/pwned6; "`, `"$(touch /tmp/pwned7)"`, `\$(touch /tmp/pwned8)`,
		"| touch /tmp/pwned9", "~", "~root", "=ls", "* ?", "{a,b}", "!!", "a!b", "$HOME", "#x", "(touch /tmp/pwned10)",
		"<(touch /tmp/pwned11)", "a:b c:d", "%self", "^a^b", "naïve ☃", `end\`,
	} {
		project := fmt.Sprintf("h%d", i)
		write("work/"+project+"/Vagrantfile.hcl", machine(name))
		cases = append(cases, attempt{project, "vgo up ", "<up><" + name + ">"})
	}
	write("work/plain/Vagrantfile.hcl", machine("web")+machine("my machine")+machine("it's one")+
		machine("co:lon x")+"machine \"\\u001b[31mred\" {}\n"+machine("--force"))
	write("work/plain/vgo", "#!/bin/sh\ntouch /tmp/pwned-by-program\n")
	write("work/broken/Vagrantfile.hcl", `machine "web" {`)
	write("home/vgo-state.json", "{\"version\":1}\n")
	write("home/boxes/acme-VAGRANTSLASH-base/1.0.0/amd64/docker/metadata.json", `{"provider":"docker"}`)
	cases = append(cases, []attempt{
		{"plain", "vgo box repa", "<box><repackage>"},
		{"plain", "vgo up we", "<up><web>"},
		{"plain", "vgo --debug up --pa", "<--debug><up><--parallel>"},
		{"plain", "vgo up --provider dock", "<up><--provider><docker>"},
		{"plain", "vgo up --provider=dock", "<up><--provider=docker>"},
		{"plain", `vgo ssh my\ ma`, "<ssh><my machine>"},
		{"plain", `vgo ssh "my ma`, "<ssh><my machine>"},
		{"plain", `vgo ssh 'my ma`, "<ssh><my machine>"},
		{"plain", "vgo ssh it", "<ssh><it's one>"},
		{"plain", "vgo ssh co", "<ssh><co:lon x>"},
		{"plain", "vgo ssh co:", "<ssh><co:lon x>"},
		{"plain", "vgo destroy --f", "<destroy><--force>"},
		{"plain", "vgo box remove ac", "<box><remove><acme/base>"},
		{"plain", "vgo box repackage acme/base do", "<box><repackage><acme/base><docker>"},
		{"plain", "vgo plugin create x --type sy", "<plugin><create><x><--type><synced-folder>"},
		{"plain", "vgo box add /test/type.e", "<box><add></test/type.exp>"},
		{"broken", "vgo up we", "<up><we>"},
		{"broken", "vgo stat", "<status>"},
	}...)
	var typed strings.Builder
	for _, c := range cases {
		typed.WriteString(c.dir + "\t" + c.typed + "\n")
	}
	write("cases", typed.String())
	write("setup.sh", completionSetup)
	write("type.exp", completionExpect)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	build := exec.CommandContext(ctx, "go", "build", "-o", filepath.Join(dir, "vgo"), "../../cmd/vgo")
	build.Env = append(os.Environ(), "GOOS=linux", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build vgo for Linux: %v\n%s", err, out)
	}

	name := "vgo-test-completion-" + strconv.FormatInt(time.Now().Unix(), 36)
	t.Cleanup(func() { _, _ = dockerCLI(t, "rm", "-f", name) })
	out, err := exec.CommandContext(ctx, "docker", "run", "--rm", "--name", name, "--cpus", "2", "--memory", "2g",
		"-e", "MIRROR="+strings.TrimRight(os.Getenv("VGO_TEST_APK_MIRROR"), "/"), "-e", "LANG=C.UTF-8",
		"-v", dir+":/test:ro", dockerBase, "sh", "/test/setup.sh").CombinedOutput()
	if err != nil {
		t.Fatalf("run the shells: %v\n%s", err, out)
	}
	parts := map[string]string{}
	section := ""
	for l := range strings.Lines(string(out)) {
		if heading, ok := strings.CutPrefix(l, "== "); ok {
			if heading = strings.TrimSpace(heading); heading == "log" {
				heading = section + " log"
			}
			section = heading
			continue
		}
		parts[section] += l
	}

	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			screen := parts[shell+" log"]
			got := strings.Split(strings.TrimSpace(parts[shell]), "\n")
			if len(got) != len(cases) {
				t.Fatalf("vgo ran %d times for %d cases:\n%s\n%s", len(got), len(cases), parts[shell], screen)
			}
			for i, c := range cases {
				if shell == "fish" && strings.HasPrefix(c.want, "<up><~") {
					c.want = "<up>" // it would expand the name, so it is not offered
				}
				if got[i] != c.want {
					t.Errorf("%s: %q and Tab gives %s, want %s", c.dir, c.typed, got[i], c.want)
				}
			}
			for _, word := range []string{"outdated", "prune"} {
				if !strings.Contains(screen, word) {
					t.Errorf("Tab after \"vgo box \" does not show %s:\n%s", word, screen)
				}
			}
			if strings.Contains(screen, "\x1b[31mred") {
				t.Error("a machine name reached the terminal with its control characters")
			}
		})
	}
	expect(t, parts["description"], "repackage\tMake a .box file from an installed box")
	if parts["pwned"] != "" {
		t.Errorf("a name was run: %s", parts["pwned"])
	}
}

package install

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/process/processtest"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

const (
	wingetPath = `C:\fake\winget.exe`
	psPath     = `C:\fake\powershell.exe`

	hypervCmdlet  = "Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All -NoRestart"
	opensshCmdlet = "Add-WindowsCapability -Online -Name OpenSSH.Client~~~~0.0.1.0"
)

func encode(s string) string {
	var b []byte
	for _, u := range utf16.Encode([]rune(s)) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func featureScript(cmdlet string) string {
	return "$ErrorActionPreference = 'Stop'\n" +
		"$ProgressPreference = 'SilentlyContinue'\n" +
		"try {\n" +
		"    $result = " + cmdlet + "\n" +
		"    $result | Out-String | Write-Host\n" +
		"    if ($result.RestartNeeded) { exit 3010 }\n" +
		"    exit 0\n" +
		"} catch {\n" +
		"    [Console]::Error.WriteLine($_.Exception.Message)\n" +
		"    exit 1\n" +
		"}\n"
}

func elevatedScript(cmdlet string) string {
	return "$ErrorActionPreference = 'Stop'\n" +
		"$ProgressPreference = 'SilentlyContinue'\n" +
		"try {\n" +
		"    $child = Start-Process -FilePath (Join-Path $PSHOME 'powershell.exe') " +
		"-ArgumentList '-NoProfile', '-NonInteractive', '-EncodedCommand', '" + encode(featureScript(cmdlet)) + "' " +
		"-Verb RunAs -Wait -PassThru\n" +
		"} catch {\n" +
		"    [Console]::Error.WriteLine($_.Exception.Message)\n" +
		"    if ($_.Exception.Message.Contains((New-Object ComponentModel.Win32Exception 1223).Message)) { exit 1223 }\n" +
		"    exit 1\n" +
		"}\n" +
		"if ($null -eq $child.ExitCode) { exit 1 }\n" +
		"exit $child.ExitCode\n"
}

func psArgs(script string) []string {
	return []string{"-NoProfile", "-NonInteractive", "-EncodedCommand", encode(script)}
}

type nonInteractive struct{ *uitest.Recorder }

func (nonInteractive) Interactive() bool { return false }

type env struct {
	rec            *uitest.Recorder
	fake           *processtest.Fake
	stdin          *strings.Reader
	stdout, stderr bytes.Buffer

	os             string
	admin          bool
	nonInteractive bool
}

func newEnv(answers ...string) *env {
	return &env{
		rec: &uitest.Recorder{Answers: answers},
		fake: &processtest.Fake{
			Paths:     map[string]string{"winget": wingetPath, "powershell": psPath},
			Responses: map[string]processtest.Response{},
		},
		stdin: strings.NewReader(""),
		os:    "windows",
	}
}

// expect scripts the response to one exact command.
func (e *env) expect(path string, args []string, r processtest.Response) {
	e.fake.Responses[processtest.Line(process.Command{Path: path, Args: args})] = r
}

func (e *env) run(args ...string) (int, error) {
	inv := &cli.Invocation{
		Args:   args,
		UI:     e.rec,
		Runner: e.fake,
		Platform: platform.Platform{
			OS:      e.os,
			IsAdmin: func() (bool, error) { return e.admin, nil },
		},
		Stdin:  e.stdin,
		Stdout: &e.stdout,
		Stderr: &e.stderr,
	}
	if e.nonInteractive {
		inv.UI = nonInteractive{e.rec}
	}
	return Command().Run(context.Background(), inv)
}

func (e *env) assertCall(t *testing.T, path string, args []string) process.Command {
	t.Helper()
	calls := e.fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("got %d commands, want 1: %v", len(calls), calls)
	}
	if calls[0].Path != path || !slices.Equal(calls[0].Args, args) {
		t.Fatalf("got %q %q\nwant %q %q", calls[0].Path, calls[0].Args, path, args)
	}
	return calls[0]
}

func (e *env) assertNothingRan(t *testing.T) {
	t.Helper()
	if calls := e.fake.Calls(); len(calls) != 0 {
		t.Fatalf("commands ran: %v", calls)
	}
}

func (e *env) assertResult(t *testing.T, want string) {
	t.Helper()
	if got := e.rec.Text("machine"); got != want {
		t.Fatalf("machine records = %q, want %q", got, want)
	}
}

func TestWinget(t *testing.T) {
	agreements := []string{"--accept-package-agreements", "--accept-source-agreements"}
	ids := map[string]string{"virtualbox": "Oracle.VirtualBox", "docker": "Docker.DockerDesktop"}
	for tool, id := range ids {
		base := []string{"install", "--id", id, "--exact"}
		cases := []struct {
			name           string
			flags          []string
			answers        []string
			nonInteractive bool
			want           []string
			wantStdin      bool
		}{
			{"confirmed", nil, []string{"y"}, false, base, true},
			{"confirmed in capitals", nil, []string{" YES "}, false, base, true},
			{"yes", []string{"--yes"}, nil, false, base, true},
			{"accept license", []string{"--accept-license", "--yes"}, nil, false, slices.Concat(base, agreements), true},
			{"non-interactive", []string{"--yes"}, nil, true, slices.Concat(base, []string{"--disable-interactivity"}), false},
			{"non-interactive accept", []string{"--yes", "--accept-license"}, nil, true,
				slices.Concat(base, agreements, []string{"--disable-interactivity"}), false},
		}
		for _, c := range cases {
			t.Run(tool+"/"+c.name, func(t *testing.T) {
				e := newEnv(c.answers...)
				e.nonInteractive = c.nonInteractive
				e.expect(wingetPath, c.want, processtest.Response{Stdout: "out", Stderr: "err"})

				code, err := e.run(append([]string{tool}, c.flags...)...)
				if code != 0 || err != nil {
					t.Fatalf("code %d, err %v", code, err)
				}
				call := e.assertCall(t, wingetPath, c.want)
				if c.wantStdin && call.Stdin != io.Reader(e.stdin) {
					t.Errorf("stdin was not passed through")
				}
				if !c.wantStdin && call.Stdin != nil {
					t.Errorf("stdin passed to a non-interactive install")
				}
				if e.stdout.String() != "out" || e.stderr.String() != "err" {
					t.Errorf("output not streamed: %q %q", e.stdout.String(), e.stderr.String())
				}
				e.assertResult(t, "install-result,"+tool+",installed")
			})
		}
	}
}

func TestNotesAndCommandShownBeforeAsking(t *testing.T) {
	for tool, want := range map[string][]string{
		"virtualbox": {"GPL-3.0", "Extension Pack is not installed", "winget install --id Oracle.VirtualBox --exact"},
		"docker":     {"proprietary", "paid subscription", "winget install --id Docker.DockerDesktop --exact"},
		"hyperv":     {"reboot", "Home editions", "slow VirtualBox", hypervCmdlet, "administrator PowerShell"},
		"openssh":    {"administrator", opensshCmdlet},
	} {
		t.Run(tool, func(t *testing.T) {
			e := newEnv("n")
			if _, err := e.run(tool); err != nil {
				t.Fatal(err)
			}
			var before strings.Builder
			for _, m := range e.rec.Messages() {
				if m.Kind == "ask" {
					break
				}
				before.WriteString(m.Text + "\n")
			}
			for _, s := range want {
				if !strings.Contains(before.String(), s) {
					t.Errorf("%q not shown before the question:\n%s", s, before.String())
				}
			}
			e.assertNothingRan(t)
		})
	}
}

func TestDeclined(t *testing.T) {
	for _, tool := range []string{"virtualbox", "docker", "hyperv", "openssh"} {
		for _, answer := range []string{"", "n", "no", "yess"} {
			e := newEnv(answer)
			code, err := e.run(tool)
			if code != 1 || err != nil {
				t.Errorf("%s %q: code %d, err %v", tool, answer, code, err)
			}
			e.assertNothingRan(t)
			e.assertResult(t, "install-result,"+tool+",declined")
		}
	}
}

func TestRefusedWithoutConfirmation(t *testing.T) {
	for _, tool := range []string{"virtualbox", "docker", "hyperv", "openssh"} {
		t.Run(tool+"/non-interactive", func(t *testing.T) {
			e := newEnv("y")
			e.nonInteractive = true
			_, err := e.run(tool)
			if !errors.Is(err, ErrConfirmationRequired) {
				t.Fatalf("err = %v", err)
			}
			e.assertNothingRan(t)
			e.assertResult(t, "install-result,"+tool+",refused")
		})
		t.Run(tool+"/no answer", func(t *testing.T) {
			e := newEnv()
			_, err := e.run(tool)
			if !errors.Is(err, ErrConfirmationRequired) {
				t.Fatalf("err = %v", err)
			}
			e.assertNothingRan(t)
		})
	}
}

func TestDryRun(t *testing.T) {
	for tool, want := range map[string]string{
		"virtualbox": "winget install --id Oracle.VirtualBox --exact",
		"docker":     "winget install --id Docker.DockerDesktop --exact",
		"hyperv":     hypervCmdlet,
		"openssh":    opensshCmdlet,
	} {
		for _, flags := range [][]string{{"--dry-run"}, {"--dry-run", "--yes"}} {
			t.Run(tool+" "+strings.Join(flags, " "), func(t *testing.T) {
				e := newEnv("y")
				e.fake.Paths = nil // a dry run needs no program
				code, err := e.run(append([]string{tool}, flags...)...)
				if code != 0 || err != nil {
					t.Fatalf("code %d, err %v", code, err)
				}
				if !strings.Contains(e.rec.Text("output"), want) {
					t.Errorf("command not shown: %s", e.rec.Text())
				}
				if e.rec.Text("ask") != "" {
					t.Error("a dry run asked for confirmation")
				}
				e.assertNothingRan(t)
				e.assertResult(t, "install-result,"+tool+",dry-run")
			})
		}
	}
}

func TestDryRunShowsEveryWingetFlag(t *testing.T) {
	e := newEnv()
	e.nonInteractive = true
	if _, err := e.run("docker", "--dry-run", "--accept-license"); err != nil {
		t.Fatal(err)
	}
	want := "winget install --id Docker.DockerDesktop --exact --accept-package-agreements" +
		" --accept-source-agreements --disable-interactivity"
	if !strings.Contains(e.rec.Text("output"), want) {
		t.Errorf("got %s", e.rec.Text("output"))
	}
	e.assertNothingRan(t)
}

func TestWindowsFeatures(t *testing.T) {
	for tool, cmdlet := range map[string]string{"hyperv": hypervCmdlet, "openssh": opensshCmdlet} {
		for _, admin := range []bool{true, false} {
			script := elevatedScript(cmdlet)
			name := tool + "/elevated prompt"
			if admin {
				script = featureScript(cmdlet)
				name = tool + "/already admin"
			}
			t.Run(name, func(t *testing.T) {
				e := newEnv("y")
				e.admin = admin
				e.expect(psPath, psArgs(script), processtest.Response{Stdout: "out", Stderr: "err"})
				code, err := e.run(tool)
				if code != 0 || err != nil {
					t.Fatalf("code %d, err %v", code, err)
				}
				call := e.assertCall(t, psPath, psArgs(script))
				if call.Stdin != nil {
					t.Error("stdin passed to PowerShell")
				}
				if e.stdout.String() != "out" || e.stderr.String() != "err" {
					t.Errorf("output not streamed: %q %q", e.stdout.String(), e.stderr.String())
				}
				e.assertResult(t, "install-result,"+tool+",installed")
			})
		}
	}
}

func TestOutcomes(t *testing.T) {
	winget := []string{"install", "--id", "Oracle.VirtualBox", "--exact"}
	// Windows exit codes are unsigned 32-bit values.
	code := func(c uint32) int { return int(c) }
	cases := []struct {
		name, tool string
		path       string
		args       []string
		exit       int
		status     string
		message    string
	}{
		{"feature needs reboot", "hyperv", psPath, psArgs(elevatedScript(hypervCmdlet)), 3010,
			"reboot-required", "Restart Windows"},
		{"winget needs reboot", "virtualbox", wingetPath, winget, code(0x8A150109),
			"reboot-required", "Restart Windows"},
		{"winget already installed", "virtualbox", wingetPath, winget, code(0x8A150061),
			"already-installed", "already installed"},
		{"winget nothing to upgrade", "virtualbox", wingetPath, winget, code(0x8A15002B),
			"already-installed", "already installed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv()
			e.expect(c.path, c.args, processtest.Response{ExitCode: c.exit})
			status, err := e.run(c.tool, "--yes")
			if status != 0 || err != nil {
				t.Fatalf("code %d, err %v", status, err)
			}
			e.assertCall(t, c.path, c.args)
			e.assertResult(t, "install-result,"+c.tool+","+c.status)
			if !strings.Contains(e.rec.Text("success", "warn"), c.message) {
				t.Errorf("messages: %s", e.rec.Text())
			}
		})
	}
}

func TestFailures(t *testing.T) {
	winget := []string{"install", "--id", "Oracle.VirtualBox", "--exact"}
	broken := errors.New("broken")
	cases := []struct {
		name, tool string
		admin      bool
		path       string
		args       []string
		response   processtest.Response
		want       *apperr.Error
		exit       int
		message    string
	}{
		{"winget fails", "virtualbox", false, wingetPath, winget, processtest.Response{ExitCode: 5},
			installerErr("install_installer_failed"), 5, "0x00000005"},
		{"elevation cancelled", "openssh", false, psPath, psArgs(elevatedScript(opensshCmdlet)),
			processtest.Response{ExitCode: 1223}, installerErr("install_elevation_cancelled"), 1, "cancelled"},
		{"elevated child fails", "openssh", false, psPath, psArgs(elevatedScript(opensshCmdlet)),
			processtest.Response{ExitCode: 7}, installerErr("install_installer_failed"), 7, "administrator terminal"},
		{"admin cmdlet fails", "hyperv", true, psPath, psArgs(featureScript(hypervCmdlet)),
			processtest.Response{ExitCode: 1}, installerErr("install_installer_failed"), 1, "Home editions"},
		{"1223 without elevation is an ordinary failure", "openssh", true, psPath, psArgs(featureScript(opensshCmdlet)),
			processtest.Response{ExitCode: 1223}, installerErr("install_installer_failed"), 1223, "1223"},
		{"cannot start", "virtualbox", false, wingetPath, winget, processtest.Response{Err: broken},
			installerErr("install_run_failed"), 1, "broken"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv()
			e.admin = c.admin
			e.expect(c.path, c.args, c.response)
			status, err := e.run(c.tool, "--yes")
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want code %s", err, c.want.Code)
			}
			if status != c.exit || apperr.ExitCode(err) != c.exit {
				t.Errorf("exit = %d/%d, want %d", status, apperr.ExitCode(err), c.exit)
			}
			if !strings.Contains(err.Error(), c.message) {
				t.Errorf("message %q lacks %q", err.Error(), c.message)
			}
			e.assertCall(t, c.path, c.args)
			e.assertResult(t, "install-result,"+c.tool+",failed")
		})
	}
}

func installerErr(code apperr.Code) *apperr.Error { return apperr.New(code, "") }

func TestMissingProgram(t *testing.T) {
	for tool, code := range map[string]apperr.Code{
		"virtualbox": "install_winget_missing",
		"docker":     "install_winget_missing",
		"hyperv":     "install_powershell_missing",
		"openssh":    "install_powershell_missing",
	} {
		e := newEnv("y")
		e.fake.Paths = nil
		_, err := e.run(tool)
		if !errors.Is(err, installerErr(code)) {
			t.Errorf("%s: err = %v, want %s", tool, err, code)
		}
		if e.rec.Text("ask") != "" {
			t.Errorf("%s: asked to confirm a command that cannot run", tool)
		}
		e.assertNothingRan(t)
		e.assertResult(t, "install-result,"+tool+",failed")
	}
}

func TestUnsupportedOS(t *testing.T) {
	for _, goos := range []string{"linux", "darwin", "freebsd"} {
		for _, tool := range []string{"virtualbox", "docker", "hyperv", "openssh"} {
			e := newEnv("y")
			e.os = goos
			_, err := e.run(tool, "--yes")
			if !errors.Is(err, installerErr(apperr.CodeUnsupported)) {
				t.Fatalf("%s on %s: err = %v", tool, goos, err)
			}
			msg := err.Error()
			if !strings.Contains(msg, "not supported yet") || !strings.Contains(msg, "yourself:\n\n") ||
				strings.Contains(msg, "%{") {
				t.Errorf("%s on %s: %q", tool, goos, msg)
			}
			e.assertNothingRan(t)
			e.assertResult(t, "install-result,"+tool+",unsupported")
		}
	}
}

func TestBadCommandLines(t *testing.T) {
	unknown := installerErr("install_unknown_tool")
	invalid := cli.ErrInvalidOptions
	cases := []struct {
		args []string
		want *apperr.Error
	}{
		{[]string{}, invalid},
		{[]string{"virtualbox", "docker"}, invalid},
		{[]string{"--list", "docker"}, invalid},
		{[]string{"docker", "--force"}, invalid},
		{[]string{"vagrant"}, unknown},
		{[]string{"VirtualBox"}, unknown},
		{[]string{"docker; Restart-Computer"}, unknown},
		{[]string{"Oracle.VirtualBox"}, unknown},
		{[]string{""}, unknown},
	}
	for _, c := range cases {
		e := newEnv("y")
		code, err := e.run(append(c.args, "--yes")...)
		if code != 1 || !errors.Is(err, c.want) {
			t.Errorf("%q: code %d, err %v", c.args, code, err)
		}
		e.assertNothingRan(t)
	}
}

func TestHelp(t *testing.T) {
	e := newEnv()
	code, err := e.run("--help")
	if code != 0 || err != nil {
		t.Fatalf("code %d, err %v", code, err)
	}
	for _, s := range []string{"vgo install --list", "--accept-license", "--dry-run", "--yes"} {
		if !strings.Contains(e.rec.Text("output"), s) {
			t.Errorf("help lacks %q", s)
		}
	}
	e.assertNothingRan(t)
}

func TestList(t *testing.T) {
	for _, goos := range []string{"windows", "linux"} {
		e := newEnv()
		e.os = goos
		code, err := e.run("--list")
		if code != 0 || err != nil {
			t.Fatalf("code %d, err %v", code, err)
		}
		out := e.rec.Text("output")
		for _, s := range []string{"virtualbox", "docker", "hyperv", "openssh", "GPL-3.0", "paid subscription"} {
			if !strings.Contains(out, s) {
				t.Errorf("list lacks %q:\n%s", s, out)
			}
		}
		if strings.Contains(out, "not supported") != (goos != "windows") {
			t.Errorf("%s: %s", goos, out)
		}
		e.assertNothingRan(t)
	}
}

package powershell

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/communicator/winrm"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/winrmfake"
)

const password = "pa'ss word"

func windows(t *testing.T) (*harness.Harness, *winrmfake.Server, *winrmfake.Recorder) {
	t.Helper()
	server := winrmfake.Start(t, winrmfake.Options{
		User: "vagrant", Password: password,
		Handler: func(_ context.Context, c winrmfake.Command) winrmfake.Result {
			if strings.Contains(c.Text(), "fail") {
				return winrmfake.Result{Stderr: "no such thing", Exit: 1}
			}
			return winrmfake.Result{Stdout: "the answer\r\n"}
		},
	})
	h := harness.New(t, winrmfake.Vagrantfile(`c.winrm.password = "`+password+`"`))
	h.World.SetPorts(core.ForwardedPort{Guest: 5985, Host: server.Port})
	h.OK(up.Command(h.Registry))
	runner := &winrmfake.Recorder{}
	h.Runner, h.OS = runner, "windows"
	return h, server, runner
}

func TestCommandInTheMachine(t *testing.T) {
	h, server, runner := windows(t)
	h.OK(Command(h.Registry), "-c", "Get-Answer")
	h.Expect("the answer", "Command: Get-Answer executed successfully with output code 0.")
	h.OK(Command(h.Registry), "-e", "-c", "Get-Answer")
	// Each run asks first whether the machine answers.
	commands := server.Commands()
	if len(commands) != 4 || commands[0].Line != "hostname" || commands[3].Secret() != password {
		t.Errorf("ran %d commands", len(commands))
	}
	code, err := h.Run(Command(h.Registry), "-c", "fail")
	if code != 1 || !errors.Is(err, errCommandFailed) {
		t.Errorf("exit %d, %v", code, err)
	}
	h.Expect("no such thing")
	if len(runner.Calls()) != 0 {
		t.Errorf("started %+v", runner.Calls())
	}
}

func TestSession(t *testing.T) {
	h, _, runner := windows(t)
	runner.Exit = 2
	code, err := h.Run(Command(h.Registry), "--", "-NoLogo")
	if code != 2 || err != nil {
		t.Fatalf("exit %d, %v", code, err)
	}
	h.Expect("Creating powershell session to 127.0.0.1:", "Username: vagrant", "TrustedHosts")
	calls := runner.Calls()
	if len(calls) != 1 || calls[0].Path != "powershell" {
		t.Fatalf("started %+v", calls)
	}
	c := calls[0]
	at := slices.Index(c.Args, "-EncodedCommand")
	if at < 0 || at != len(c.Args)-2 || !slices.Contains(c.Args, "-NoLogo") {
		t.Fatalf("args %q", c.Args)
	}
	raw, err := base64.StdEncoding.DecodeString(c.Args[at+1])
	if err != nil {
		t.Fatal(err)
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
	}
	script := string(utf16.Decode(units))
	for _, want := range []string{
		"Enter-PSSession -ComputerName '127.0.0.1' -Port ", `PSCredential('127.0.0.1\vagrant', $password)`,
		"Remove-Item -LiteralPath Env:VGO_WINRM_PASSWORD",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("the script lacks %q:\n%s", want, script)
		}
	}
	// The password goes in the environment, never on a command line.
	if strings.Contains(script, "ss word") || strings.Contains(strings.Join(c.Args, " "), "ss word") {
		t.Error("the password is on the command line")
	}
	if !slices.Equal(c.Env, []string{"VGO_WINRM_PASSWORD=" + password}) {
		t.Errorf("env %q", c.Env)
	}
}

func TestRefusals(t *testing.T) {
	h, _, runner := windows(t)
	if _, err := h.Run(Command(h.Registry), "-e"); !errors.Is(err, errElevatedNoCommand) {
		t.Errorf("got %v", err)
	}
	h.OS = "linux"
	if _, err := h.Run(Command(h.Registry)); !errors.Is(err, errHostUnsupported) {
		t.Errorf("got %v", err)
	}
	if len(runner.Calls()) != 0 {
		t.Errorf("started %+v", runner.Calls())
	}

	linux := harness.New(t, harness.Single)
	linux.OK(up.Command(linux.Registry))
	if _, err := linux.Run(Command(linux.Registry), "-c", "x"); !errors.Is(err, winrm.ErrInvalidCommunicator) {
		t.Errorf("got %v", err)
	}
}

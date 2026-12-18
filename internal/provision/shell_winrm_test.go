package provision

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

func shellConfig(path, upload string, args []string, list bool) *config.Shell {
	s := &config.Shell{}
	if path != "" {
		s.Path = config.Value[string]{State: config.Set, V: path}
	}
	s.UploadPath.V = upload
	s.Args.V = config.ShellArgs{Values: args, List: list}
	s.PowershellArgs.V = defaultPowershellArgs
	return s
}

func TestWindowsExtension(t *testing.T) {
	for _, tt := range []struct{ path, upload, want string }{
		{"", "", ".ps1"},
		{"setup.ps1", "", ".ps1"},
		{`scripts\setup.BAT`, "", ".BAT"},
		{"setup", "", ".ps1"},
		{"setup.ps1", `C:\x\y.cmd`, ".cmd"},
		{"https://example.com/a/b.bat?x=1.sh", "", ".bat"},
	} {
		if got := windowsExtension(shellConfig(tt.path, tt.upload, nil, false)); got != tt.want {
			t.Errorf("%q, %q: %q, want %q", tt.path, tt.upload, got, tt.want)
		}
	}
}

func TestCheckWindowsShell(t *testing.T) {
	check := func(s *config.Shell, windows bool) error {
		return checkShell(&config.Provisioner{Type: typeShell, Shell: s}, windows)
	}
	s := shellConfig("", "", []string{`a"b`, "100%"}, true)
	s.PowershellArgs = config.Value[string]{State: config.Set, V: "-NoProfile"}
	if err := check(s, true); err != nil {
		t.Errorf("a PowerShell script: %v", err)
	}
	if err := check(s, false); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "powershell_args") {
		t.Errorf("in Linux: %v", err)
	}
	s = shellConfig("x.bat", "", []string{"100%"}, true)
	if err := check(s, true); !errors.Is(err, ErrInvalid) {
		t.Errorf("a batch file: %v", err)
	}
	for _, upload := range []string{`C:\a\`, "C:/a/", `C:\a"b`, "~/x"} {
		if err := check(shellConfig("", upload, nil, false), true); !errors.Is(err, ErrInvalid) {
			t.Errorf("upload_path %q: %v", upload, err)
		}
	}
	s = shellConfig("", "", nil, false)
	s.Interactive.V = true
	if err := check(s, true); !errors.Is(err, ErrUnsupported) {
		t.Errorf("interactive: %v", err)
	}
}

func TestWindowsArgument(t *testing.T) {
	for in, want := range map[string]string{
		"plain": "plain", "": `""`, "a b": `"a b"`, `say "hi"`: `"say \"hi\""`,
		`C:\dir\`: `C:\dir\`, `C:\my dir\`: `"C:\my dir\\"`, `a\"b`: `"a\\\"b"`,
	} {
		if got := windowsArgument(in); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

// powershellRuns runs a command with the PowerShell of this computer.
func powershellRuns(t *testing.T, command string) (string, int) {
	t.Helper()
	if runtime.GOOS != "windows" || testing.Short() {
		t.Skip("runs Windows PowerShell")
	}
	wrapper := filepath.Join(t.TempDir(), "wrapper.ps1")
	text := "\ufeff[Console]::OutputEncoding = [Text.Encoding]::UTF8\n" + command
	if err := os.WriteFile(wrapper, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", wrapper)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return string(out), exit.ExitCode()
	case err != nil:
		t.Fatal(err)
	}
	return string(out), 0
}

// Values of variables and items of a list of arguments reach the script as
// written, whatever they hold.
func TestWindowsCommandRuns(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my scripts")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "it's.ps1")
	body := "\ufeff[Console]::OutputEncoding = [Text.Encoding]::UTF8\n" +
		"foreach ($a in $args) { \"<$a>\" }\n\"{$env:VGO_TEST}\"\nexit 3\n"
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	values := []string{
		"plain", "a b", "", `say "hi"`, `"quoted words"`, `back\slash\`, `end slash \`, "$env:PATH `n $(1)",
		"é ‘q’ 漢", "it's", "a&b|c>d", "100%",
	}
	cfg := shellConfig("", "", values, true)
	cfg.Env.V = []config.EnvVar{{Name: "VGO_TEST", Value: "’ $x \"y\""}}

	out, status := powershellRuns(t, windowsCommand(cfg, filepath.ToSlash(script)))
	want := ""
	for _, v := range values {
		want += "<" + v + ">\r\n"
	}
	want += "{’ $x \"y\"}\r\n"
	if status != 3 || out != want {
		t.Errorf("status %d, output\n%q, want\n%q", status, out, want)
	}
}

// One string of arguments is PowerShell, as in Vagrant.
func TestWindowsCommandOfOneString(t *testing.T) {
	script := filepath.Join(t.TempDir(), "a.ps1")
	if err := os.WriteFile(script, []byte("param($Name)\n\"<$Name>\"\nexit 4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := shellConfig("", "", []string{"-Name 'two words'"}, false)
	out, status := powershellRuns(t, windowsCommand(cfg, filepath.ToSlash(script)))
	if status != 4 || out != "<two words>\r\n" {
		t.Errorf("status %d, output %q", status, out)
	}
}

func TestWindowsBatchRuns(t *testing.T) {
	script := filepath.Join(t.TempDir(), "my batch.bat")
	if err := os.WriteFile(script, []byte("@echo off\r\necho \"[%~1][%~2]\"\r\nexit /b 5\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := shellConfig("x.bat", "", []string{"a b", "c&d"}, true)
	out, status := powershellRuns(t, windowsCommand(cfg, filepath.ToSlash(script)))
	if status != 5 || out != "\"[a b][c&d]\"\r\n" {
		t.Errorf("status %d, output %q", status, out)
	}
}

// windowsMachine is enough of a machine for "check".
type windowsMachine struct{ core.MachineContext }

func (windowsMachine) Config() *config.Config {
	c := &config.Config{}
	c.VM.Communicator.V = config.CommunicatorWinRM
	return c
}

func TestWindowsOnlyTypes(t *testing.T) {
	// The guest-only provisioners need Linux.
	for _, p := range []*config.Provisioner{
		{Type: "docker", Container: &config.Container{}},
		{Type: "ansible_local", Ansible: &config.Ansible{}},
		{Type: "ansible", Ansible: &config.Ansible{}},
	} {
		m := windowsMachine{}
		if err := (provisioning{}).check(m, p); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "winrm") {
			t.Errorf("%s: %v", p.Type, err)
		}
	}
}

package guest

import (
	"encoding/base64"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/communicator/winrm"
)

// The scripts of the Windows guest change the system they run in, so they are
// only parsed here, with the PowerShell of this computer.
func TestWindowsScriptsParse(t *testing.T) {
	if testing.Short() {
		t.Skip("runs PowerShell")
	}
	program, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("there is no powershell.exe")
	}
	scripts := map[string]string{
		"probe":  windowsProbe,
		"rename": "$name = " + winrm.Quote("web") + "\n" + renameScript,
		"boot":   startedAt,
		"reboot": rebootScript,
		"mount":  "$point = '/vagrant'\n$name = 'vagrant'\n" + mountScript,
	}
	for name, script := range scripts {
		command := "$errors = $null\n" +
			"[void][System.Management.Automation.Language.Parser]::ParseInput([Text.Encoding]::UTF8.GetString(" +
			"[Convert]::FromBase64String($env:VGO_SCRIPT)), [ref]$null, [ref]$errors)\n" +
			"$errors | ForEach-Object { $_.Message }"
		cmd := exec.CommandContext(t.Context(), program, "-NoProfile", "-NonInteractive", "-Command", command)
		cmd.Env = append(os.Environ(), "VGO_SCRIPT="+base64.StdEncoding.EncodeToString([]byte(script)))
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "" {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
}

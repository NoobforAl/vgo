// SPDX-License-Identifier: MIT

package hyperv

import (
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
)

// hostile is text that would do harm if it ever became part of a script.
const hostile = `x"; Remove-VM -Name * -Force; $(Stop-Computer) ' & | ` + "`n \u00fc\u2019\U0001F600"

// rubyString writes text as a single quoted string of a Vagrantfile.
func rubyString(text string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(text) + "'"
}

// The fake host refuses every command that is not one of the embedded scripts
// word for word, so that a passing run shows that no value became code. This
// test shows that the values arrive unchanged as data.
func TestHostileNamesStayData(t *testing.T) {
	h := newHarnessIn(t, `it's a $(calc) & ;project`, vagrantfile(
		`  config.vm.network "public_network", bridge: `+rubyString(hostile),
		`  config.vm.provider("hyperv") { |v| v.vmname = `+rubyString(hostile)+` }`,
	))
	h.addBox(defaultBox())
	h.host.switches = []vmSwitch{defaultSwitch, {ID: otherSwitch.ID, Name: hostile, Type: "External"}}
	h.do("up")
	h.do("snapshot_save", snapshot(core.SnapshotRequest{Name: hostile}))
	h.do("snapshot_restore", snapshot(core.SnapshotRequest{Name: hostile, Delete: true}))

	vm := h.only()
	if vm.name != hostile || vm.switchID != otherSwitch.ID {
		t.Errorf("name %q, switch %q", vm.name, vm.switchID)
	}
	imported := h.host.ran(scriptImport)[0].in
	if dir, _ := imported["dataDir"].(string); !strings.Contains(dir, `it's a $(calc) & ;project`) {
		t.Errorf("dataDir %q", dir)
	}
	saved := 0
	for _, c := range h.host.ran(scriptSnapshot) {
		if c.in["action"] == snapshotList {
			continue
		}
		saved++
		if c.in["name"] != hostile {
			t.Errorf("%v of %q", c.in["action"], c.in["name"])
		}
	}
	if saved != 3 {
		t.Errorf("%d snapshot commands, want 3", saved)
	}
	for _, c := range h.host.calls {
		for _, arg := range c.args {
			if strings.Contains(arg, "Remove-VM") || strings.Contains(arg, "calc") {
				t.Errorf("a value is on the command line of %s", c.script)
			}
		}
	}
}

// Windows takes no more than 32767 characters on a command line.
func TestCommandLinesFit(t *testing.T) {
	s := shell{path: `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`}
	for _, name := range allScripts {
		text, err := script(name)
		if err != nil {
			t.Fatal(err)
		}
		c, err := s.command(text, nil)
		if err != nil {
			t.Fatal(err)
		}
		length := len(c.Path) + 2
		for _, arg := range c.Args {
			length += len(arg) + 1
		}
		if length >= 32767 {
			t.Errorf("the command line of %q has %d characters", name, length)
		}
		if !c.Shield {
			t.Errorf("%q is not shielded from Ctrl-C", name)
		}
	}
}

// The wildcard forms of the cmdlets must not come back: a name with "*" would
// match other machines, checkpoints or switches.
func TestScriptsLookNothingUpByName(t *testing.T) {
	for _, name := range allScripts {
		text, err := script(name)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(text, "\n") {
			for _, cmdlet := range []string{
				"Get-VM -Name", "Get-VMSwitch -Name", "Remove-VMSnapshot -Name", "Restore-VMSnapshot -Name",
				"Invoke-Expression", "iex ", "ScriptBlock]::Create",
			} {
				if strings.Contains(line, cmdlet) {
					t.Errorf("%s: %q", name, line)
				}
			}
		}
	}
}

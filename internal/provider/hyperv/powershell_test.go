// SPDX-License-Identifier: MIT

package hyperv

import (
	"errors"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
)

// The tests in this file start the PowerShell of this computer. Nothing they run
// changes anything: scripts are parsed, not run, and Hyper-V is only asked.

func realShell(t *testing.T) shell {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("needs Windows PowerShell")
	}
	path, err := process.Exec{}.LookPath(powershellName)
	if err != nil {
		t.Skip(err)
	}
	return shell{runner: process.Exec{}, path: path}
}

// probe is the text of a script of a test, with what every script starts with.
func probe(t *testing.T, body string) string {
	t.Helper()
	prelude, err := scripts.ReadFile("scripts/" + scriptPrelude + ".ps1")
	if err != nil {
		t.Fatal(err)
	}
	return string(prelude) + "\n" + body
}

func TestRealTransport(t *testing.T) {
	s := realShell(t)
	type values struct {
		Text  string   `json:"text"`
		List  []string `json:"list"`
		One   []string `json:"one"`
		None  []string `json:"none"`
		Flag  bool     `json:"flag"`
		Count int      `json:"count"`
	}
	in := values{
		Text: hostile + "\r\n\t\\ <>", List: []string{hostile, "b"}, One: []string{"a"}, None: []string{},
		Flag: true, Count: 8192,
	}
	var out values
	echo := `Write-VgoLine 'vgo-result:' @{
    text = $vgo.text; list = @($vgo.list); one = @($vgo.one); none = @($vgo.none); flag = $vgo.flag; count = $vgo.count
}`
	if err := s.run(t.Context(), "echo", probe(t, echo), in, &out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Errorf("sent\n%#v\ngot\n%#v", in, out)
	}

	err := s.run(t.Context(), "fail", probe(t, `throw ('no ' + $vgo.text)`), values{Text: "such \u00fc $(x)"}, nil)
	if !errors.Is(err, ErrPowerShell) || !strings.Contains(err.Error(), "no such \u00fc $(x)") {
		t.Errorf("a failing script: %v", err)
	}
}

// Every script must parse, and every Hyper-V command in it must exist with the
// parameters it is given, which this computer can tell when it has the module.
func TestRealScriptsParse(t *testing.T) {
	s := realShell(t)
	type item struct {
		Name string `json:"name"`
		Text string `json:"text"`
	}
	var in struct {
		Scripts []item `json:"scripts"`
	}
	for _, name := range allScripts {
		text, err := script(name)
		if err != nil {
			t.Fatal(err)
		}
		in.Scripts = append(in.Scripts, item{name, text})
	}
	const check = `
$problems = @()
$checked = 0
$module = [bool](Get-Command Hyper-V\Get-VM -ErrorAction SilentlyContinue)
foreach ($item in $vgo.scripts) {
    $tokens = $null
    $errors = $null
    $tree = [System.Management.Automation.Language.Parser]::ParseInput($item.text, [ref]$tokens, [ref]$errors)
    foreach ($e in $errors) { $problems += "$($item.name) line $($e.Extent.StartLineNumber): $($e.Message)" }
    if (-not $module) { continue }
    $calls = $tree.FindAll({ param($n) $n -is [System.Management.Automation.Language.CommandAst] }, $true)
    foreach ($call in $calls) {
        $name = $call.GetCommandName()
        if ($name -notlike 'Hyper-V\*') { continue }
        $command = Get-Command $name -ErrorAction SilentlyContinue
        if ($null -eq $command) { $problems += "$($item.name): there is no $name"; continue }
        $used = @($call.CommandElements |
                Where-Object { $_ -is [System.Management.Automation.Language.CommandParameterAst] } |
                ForEach-Object { $_.ParameterName })
        $fits = @($command.ParameterSets | Where-Object {
                $names = @($_.Parameters | ForEach-Object { $_.Name })
                -not @($used | Where-Object { $names -notcontains $_ }).Count
            })
        if (-not $fits.Count) { $problems += "$($item.name): $name takes no -$($used -join ' -') together" }
        $checked++
    }
}
Write-VgoLine 'vgo-result:' @{ problems = @($problems); checked = $checked }
`
	var out struct {
		Problems []string `json:"problems"`
		Checked  int      `json:"checked"`
	}
	if err := s.run(t.Context(), "parse", probe(t, check), in, &out); err != nil {
		t.Fatal(err)
	}
	for _, p := range out.Problems {
		t.Error(p)
	}
	t.Logf("%d Hyper-V commands checked against the module", out.Checked)
}

// The read-only scripts, run for real. What they answer depends on the computer.
func TestRealHyperVReadOnly(t *testing.T) {
	s := realShell(t)
	d := Descriptor(Options{Platform: platform.Platform{OS: "windows"}, Runner: process.Exec{}})
	err := d.Usable(t.Context())
	t.Logf("Usable: %v", err)
	if err != nil && !errors.Is(err, ErrNotEnabled) && !errors.Is(err, ErrNotAllowed) &&
		!errors.Is(err, ErrServiceStopped) {
		t.Errorf("the check script failed: %v", err)
	}

	var got status
	err = s.call(t.Context(), scriptStatus, statusInput{VM: "00000000-0000-0000-0000-000000000000"}, &got)
	switch {
	case err == nil && got.State == "not_created":
	case errors.Is(err, ErrPowerShell):
		t.Logf("status: %v", err) // no rights, or no Hyper-V
	default:
		t.Errorf("status of no machine: %+v %v", got, err)
	}
}

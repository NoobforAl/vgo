// SPDX-License-Identifier: MIT

package winrm

import (
	"encoding/base64"
	"strings"
)

const (
	// maxCommandLine is the longest command line cmd.exe, which starts every
	// command of a WinRM shell, takes.
	maxCommandLine = 8000
	// lineBytes is how many bytes go into one line of standard input, which in
	// base64 are 3000 characters. A multiple of 3, so lines need no padding.
	lineBytes = 2250
	// endOfInput is the line that says that all has arrived.
	endOfInput = "."
)

// Quote makes s one literal of PowerShell. PowerShell takes the typographic
// apostrophes for the plain one, so they are doubled too.
func Quote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\'', '‘', '’', '‚', '‛':
			b.WriteRune(r)
		}
		b.WriteRune(r)
	}
	b.WriteByte('\'')
	return b.String()
}

// The command line around a script in base64.
const (
	commandStart = "powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -OutputFormat Text " +
		`-Command "& ([ScriptBlock]::Create([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('`
	commandEnd = `'))))"`
)

// encoded is the command line that runs script. The library's Powershell, and
// Vagrant, use -EncodedCommand, with which Windows PowerShell writes its errors
// as CLIXML when they are not shown on a console.
func encoded(script string) string {
	return commandStart + base64Text("$ProgressPreference = 'SilentlyContinue'\n"+script) + commandEnd
}

// wrap makes a command of code. Its exit status is that of "exit", else 0 when
// the last statement went well and the status of the last program, or 1, when
// it did not.
func wrap(code string) string {
	return "try { [Console]::OutputEncoding = [Text.Encoding]::UTF8 } catch {}\n" +
		code +
		"\nif (-not $?) { if ($LASTEXITCODE) { exit $LASTEXITCODE }; exit 1 }\nexit 0"
}

// bootstrap runs a script that arrives on standard input, for one that is too
// long for a command line, or that comes with a secret, which must not be on
// one: the first line is the secret, left in base64 in $vgoSecret, the others
// are the script.
const bootstrap = `$ProgressPreference = 'SilentlyContinue'
$vgoSecret = [Console]::In.ReadLine()
$vgoCode = ''
while ($true) {
  $vgoLine = [Console]::In.ReadLine()
  if ($null -eq $vgoLine) { [Console]::Error.WriteLine('the script did not arrive whole'); exit 1 }
  if ($vgoLine -eq '.') { break }
  $vgoCode += $vgoLine
}
& ([ScriptBlock]::Create([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($vgoCode))))`

// base64Text is s as the scripts of the machine read it.
func base64Text(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// scriptInput is the standard input of bootstrap. Lines end as a console has
// them.
func scriptInput(secret, script string) string {
	var b strings.Builder
	b.WriteString(base64Text(secret) + "\r\n")
	for data := []byte(script); len(data) > 0; {
		n := min(len(data), lineBytes)
		b.WriteString(base64.StdEncoding.EncodeToString(data[:n]) + "\r\n")
		data = data[n:]
	}
	b.WriteString(endOfInput + "\r\n")
	return b.String()
}

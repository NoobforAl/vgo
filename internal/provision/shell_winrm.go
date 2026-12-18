// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

// The shell provisioner in a Windows guest (provision_winrm). The commands here
// are PowerShell.

package provision

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/NoobforAl/vgo/internal/communicator/winrm"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

const (
	defaultWindowsUploadPath = "C:/tmp/vagrant-shell"
	powershellExtension      = ".ps1"
)

var (
	executionPolicy = regexp.MustCompile(`(?i)[-/]ExecutionPolicy`)
	outputFormat    = regexp.MustCompile(`(?i)[-/]OutputFormat`)
	// byteOrderMark says that a script is UTF-8; without it Windows PowerShell
	// reads it in the code page of the system.
	byteOrderMark = []byte{0xEF, 0xBB, 0xBF}
)

// windowsExtension is what the file of the script ends with in the machine,
// which says what runs it: ".ps1" runs in PowerShell, anything else in cmd.
func windowsExtension(cfg *config.Shell) string {
	uploaded := strings.ReplaceAll(cfg.UploadPath.V, `\`, "/")
	if ext := path.Ext(uploaded); ext != "" {
		return ext
	}
	source := cfg.Path.V
	if remoteScript.MatchString(source) {
		if u, err := url.Parse(source); err == nil {
			source = u.Path
		}
	}
	if ext := path.Ext(strings.ReplaceAll(source, `\`, "/")); ext != "" {
		return ext
	}
	return powershellExtension
}

// checkWindowsShell refuses what a Windows guest cannot be given unchanged.
func checkWindowsShell(p *config.Provisioner) error {
	s := p.Shell
	invalid := func(reason string) error {
		return ErrInvalid.With("provisioner", label(p)).With("reason", reason)
	}
	if strings.ContainsAny(s.UploadPath.V, `"%`) {
		return invalid(`upload_path must not hold " or %`)
	}
	if strings.EqualFold(windowsExtension(s), powershellExtension) || !s.Args.V.List {
		return nil
	}
	for _, a := range s.Args.V.Values {
		if strings.ContainsAny(a, "\"%\r\n") {
			return invalid("cmd.exe, which runs this script, cannot be given an argument with \",\n" +
				"% or a line break unchanged; write args as one string")
		}
	}
	return nil
}

// windowsArgument writes s as one argument of a command line, as programs of
// Windows read it.
func windowsArgument(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n\v\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	backslashes := 0
	for _, r := range s {
		switch r {
		case '\\':
			backslashes++
			continue
		case '"':
			// Those before a quote are doubled, and it gets one of its own.
			b.WriteString(strings.Repeat(`\`, 2*backslashes+1))
		default:
			b.WriteString(strings.Repeat(`\`, backslashes))
		}
		backslashes = 0
		b.WriteRune(r)
	}
	b.WriteString(strings.Repeat(`\`, 2*backslashes))
	b.WriteByte('"')
	return b.String()
}

// windowsCommand runs the uploaded script with its variables and arguments.
// Unlike Vagrant, the values of variables and the items of a list of arguments
// arrive as written; one string of arguments is PowerShell, as there.
func windowsCommand(cfg *config.Shell, uploaded string) string {
	var b strings.Builder
	for _, e := range cfg.Env.V {
		b.WriteString("$env:" + e.Name + " = " + winrm.Quote(e.Value) + "\n")
	}

	file := strings.ReplaceAll(uploaded, "/", `\`)
	switch {
	case strings.HasPrefix(file, `\`):
		file = "c:" + file
	case !strings.ContainsAny(file, `\:`):
		file = `.\` + file // PowerShell would search PATH
	}
	options := cfg.PowershellArgs.V
	if !executionPolicy.MatchString(options) {
		options += " -ExecutionPolicy Bypass"
	}
	if !outputFormat.MatchString(options) {
		options += " -OutputFormat Text"
	}
	batch := !strings.EqualFold(path.Ext(uploaded), powershellExtension)

	args := cfg.Args.V
	if !args.List && len(args.Values) > 0 {
		if batch {
			b.WriteString("& cmd.exe /q /c " + winrm.Quote(file))
		} else {
			b.WriteString("& powershell.exe " + options + " -File " + winrm.Quote(file))
		}
		b.WriteString(" " + strings.Join(args.Values, " ") + "\nexit $LASTEXITCODE")
		return b.String()
	}

	// The command line is made here: Windows PowerShell does not quote the
	// arguments it passes to a program as the program reads them.
	program, line := "powershell.exe", options+" -File "+windowsArgument(file)
	for _, a := range args.Values {
		line += " " + windowsArgument(a)
	}
	if batch {
		program, line = "cmd.exe", `/q /c ""`+file+`"`
		for _, a := range args.Values {
			line += ` "` + a + `"`
		}
		line += `"`
	}
	b.WriteString("$start = New-Object System.Diagnostics.ProcessStartInfo\n" +
		"$start.FileName = " + winrm.Quote(program) + "\n" +
		"$start.Arguments = " + winrm.Quote(line) + "\n" +
		"$start.UseShellExecute = $false\n" +
		"$start.RedirectStandardInput = $true\n" +
		"$process = [System.Diagnostics.Process]::Start($start)\n" +
		"$process.StandardInput.Close()\n" + // the script gets no input
		"$process.WaitForExit()\n" +
		"exit $process.ExitCode")
	return b.String()
}

// windowsScript uploads the script and runs it in a Windows guest.
func (s provisioning) windowsScript(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) (err error) {
	cfg, ui := p.Shell, t.Machine.UI()
	body, shown, err := s.content(ctx, t.Machine, p)
	if err != nil {
		return err
	}
	// The line endings stay: Windows takes both.
	extension := windowsExtension(cfg)
	if !cfg.Binary.V && strings.EqualFold(extension, powershellExtension) && utf8.Valid(body) &&
		bytes.ContainsFunc(body, func(r rune) bool { return r >= utf8.RuneSelf }) &&
		!bytes.HasPrefix(body, byteOrderMark) {
		body = append(append([]byte{}, byteOrderMark...), body...)
	}
	local, err := temporary(body)
	if err != nil {
		return err
	}
	defer func() {
		if removeErr := os.Remove(local); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) && err == nil {
			err = fmt.Errorf("remove the copy of the script: %w", removeErr)
		}
	}()

	uploaded := cfg.UploadPath.V
	if uploaded == "" {
		uploaded = defaultWindowsUploadPath
	}
	uploaded = strings.ReplaceAll(uploaded, `\`, "/")
	if path.Ext(uploaded) == "" {
		uploaded += extension
	}
	if err = t.Communicator.Upload(ctx, local, uploaded); err != nil {
		return err //nolint:wrapcheck // the communicator says what failed
	}
	if name := cfg.Name.V; name != "" {
		shown = "script: " + name
	}
	ui.Detail("Running: " + shown)
	return runScript(ctx, t, windowsCommand(cfg, uploaded), cfg.Privileged.Or(true))
}

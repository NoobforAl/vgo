// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package hyperv

import (
	"bytes"
	"context"
	"embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode/utf16"

	"github.com/NoobforAl/vgo/internal/process"
)

// Every value reaches a script as JSON on its standard input. A script is the
// text of two embedded files and nothing else: no value of a project or a box is
// ever written into PowerShell code or onto the command line.

//go:embed scripts/*.ps1
var scripts embed.FS

// The scripts, by the name of their file.
const (
	scriptPrelude   = "common"
	scriptCheck     = "check"
	scriptAccess    = "access"
	scriptSwitches  = "switches"
	scriptDisks     = "disks"
	scriptImport    = "import"
	scriptFind      = "find"
	scriptConfigure = "configure"
	scriptStatus    = "status"
	scriptPower     = "power"
	scriptSnapshot  = "snapshot"
)

const (
	resultTag = "vgo-result:"
	errorTag  = "vgo-error:"
	// powershellName is Windows PowerShell, which has the Hyper-V module.
	powershellName = "powershell.exe"
)

// shell runs the scripts.
type shell struct {
	runner process.Runner
	path   string
}

// script returns the text of one script with what every one starts with.
func script(name string) (string, error) {
	var out strings.Builder
	for _, part := range []string{scriptPrelude, name} {
		data, err := scripts.ReadFile("scripts/" + part + ".ps1")
		if err != nil {
			return "", fmt.Errorf("read the script %q: %w", part, err)
		}
		out.Write(data)
		out.WriteByte('\n')
	}
	return out.String(), nil
}

// encodeCommand writes a script as -EncodedCommand takes it.
func encodeCommand(text string) string {
	units := utf16.Encode([]rune(text))
	raw := make([]byte, 2*len(units))
	for i, u := range units {
		binary.LittleEndian.PutUint16(raw[2*i:], u)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

// asciiJSON is the JSON of v with everything outside ASCII escaped, so that the
// code page PowerShell reads its input with changes nothing.
func asciiJSON(v any) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("write the values for PowerShell: %w", err)
	}
	var out bytes.Buffer
	for _, r := range string(data) {
		switch {
		case r < 0x80:
			out.WriteRune(r)
		case r > 0xFFFF:
			high, low := utf16.EncodeRune(r)
			fmt.Fprintf(&out, `\u%04x\u%04x`, high, low)
		default:
			fmt.Fprintf(&out, `\u%04x`, r)
		}
	}
	return out.Bytes(), nil
}

// command is the program that runs the text of a script with the values in.
func (s shell) command(text string, in any) (process.Command, error) {
	if in == nil {
		in = struct{}{}
	}
	data, err := asciiJSON(in)
	if err != nil {
		return process.Command{}, err
	}
	return process.Command{
		Path: s.path,
		Args: []string{
			"-NoLogo", "-NoProfile", "-NonInteractive", "-OutputFormat", "Text",
			"-EncodedCommand", encodeCommand(text),
		},
		Stdin: bytes.NewReader(data),
		// An interrupt lets vgo finish what it is doing with Hyper-V.
		Shield: true,
	}, nil
}

// call runs a script and decodes what it answers into out, which may be nil.
func (s shell) call(ctx context.Context, name string, in, out any) error {
	text, err := script(name)
	if err != nil {
		return err
	}
	return s.run(ctx, name, text, in, out)
}

// run is call for a script given as text. Only tests pass one that is not
// embedded.
func (s shell) run(ctx context.Context, name, text string, in, out any) error {
	c, err := s.command(text, in)
	if err != nil {
		return err
	}
	res, err := s.runner.Run(ctx, c)
	if err != nil {
		return fmt.Errorf("run the Hyper-V script %q: %w", name, err)
	}
	result, failure := tagged(res.Stdout)
	if failure != nil {
		var data struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(failure, &data); err != nil || data.Message == "" {
			data.Message = string(failure)
		}
		return ErrPowerShell.With("script", name).With("message", strings.TrimSpace(data.Message))
	}
	if res.ExitCode != 0 || result == nil {
		message := plainError(string(res.Stderr))
		if message == "" {
			message = fmt.Sprintf("PowerShell ended with status %d and gave no answer", res.ExitCode)
		}
		return ErrPowerShell.With("script", name).With("message", shorten(message))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(result, out); err != nil {
		return ErrPowerShell.With("script", name).With("message", "its answer cannot be read").Wrap(err)
	}
	return nil
}

// tagged finds the answer and the failure in what a script wrote. Other lines
// are whatever PowerShell said by itself.
func tagged(stdout []byte) (result, failure []byte) {
	for line := range bytes.Lines(stdout) {
		line = bytes.TrimRight(line, "\r\n")
		if rest, ok := bytes.CutPrefix(line, []byte(resultTag)); ok {
			result = rest
		} else if rest, ok := bytes.CutPrefix(line, []byte(errorTag)); ok {
			failure = rest
		}
	}
	return result, failure
}

var errorStream = regexp.MustCompile(`<S S="Error">([^<]*)</S>`)

// plainError is what PowerShell wrote to standard error. With -EncodedCommand it
// may be XML.
func plainError(stderr string) string {
	text := strings.TrimSpace(stderr)
	if !strings.HasPrefix(text, "#< CLIXML") {
		return text
	}
	var out strings.Builder
	for _, m := range errorStream.FindAllStringSubmatch(text, -1) {
		out.WriteString(html.UnescapeString(strings.ReplaceAll(m[1], "_x000D__x000A_", "\n")))
	}
	return strings.TrimSpace(out.String())
}

func shorten(text string) string {
	const most = 2000
	if len(text) > most {
		return text[:most] + " ..."
	}
	return text
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package trigger

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/process"
)

// outputWait is how long the output of a command that ended is still read, for
// a command that left a program running behind it.
const outputWait = 5 * time.Second

// run runs the command of this computer that a trigger names. It runs in the
// working directory of vgo, as in Vagrant.
func (x Executor) run(ctx context.Context, t *config.Trigger, m Machine) error {
	runner := x.Runner
	if runner == nil {
		runner = process.Exec{}
	}
	cmd, err := x.command(runner, m.Root, t.Run)
	if err != nil {
		return ErrRun.Wrap(err)
	}
	if t.Run.Path == "" {
		m.UI.Detail("Running local: Inline script\n" + t.Run.Inline)
	} else {
		m.UI.Detail("Running local script: " + t.Run.Path)
	}

	var mu sync.Mutex
	stdout := &lineWriter{mu: &mu, say: m.UI.Detail}
	stderr := &lineWriter{mu: &mu, say: m.UI.Detail}
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = stdout, stderr, outputWait
	res, err := runner.Run(ctx, cmd)
	stdout.flush()
	stderr.flush()
	if err != nil {
		return ErrRun.Wrap(err)
	}
	if !slices.Contains(t.ExitCodes, res.ExitCode) {
		return ErrBadExit.With("code", res.ExitCode)
	}
	return nil
}

// command is how a run is started. Elsewhere than on Windows no shell is
// involved: the words of inline are the program and its arguments. On Windows
// PowerShell reads them, as in Vagrant.
func (x Executor) command(runner process.Runner, root string, s *config.HostScript) (process.Command, error) {
	path := ""
	if s.Path != "" {
		var err error
		if path, err = x.hostPath(root, s.Path); err != nil {
			return process.Command{}, err
		}
	}

	if x.Platform.OS == "windows" {
		shell, err := x.powershell(runner)
		if err != nil {
			return process.Command{}, err
		}
		text := s.Inline
		if path != "" {
			text = powershellCall(path, s.Args)
		}
		return process.Command{Path: shell, Args: []string{
			"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", text,
		}}, nil
	}

	if path != "" {
		args := s.Args.Values
		if !s.Args.List && len(args) == 1 {
			var err error
			if args, err = splitWords(args[0]); err != nil {
				return process.Command{}, fmt.Errorf("run.args: %w", err)
			}
		}
		return process.Command{Path: path, Args: args}, nil
	}
	words, err := splitWords(s.Inline)
	if err != nil {
		return process.Command{}, fmt.Errorf("run.inline: %w", err)
	}
	if len(words) == 0 {
		return process.Command{}, errors.New("run.inline names no program")
	}
	return process.Command{Path: words[0], Args: words[1:]}, nil
}

// powershell finds PowerShell: pwsh before powershell, unless
// VAGRANT_PREFERRED_POWERSHELL says otherwise.
func (x Executor) powershell(runner process.Runner) (string, error) {
	names := []string{"pwsh", "powershell"}
	if strings.TrimSuffix(x.Platform.Getenv("VAGRANT_PREFERRED_POWERSHELL"), ".exe") == "powershell" {
		slices.Reverse(names)
	}
	for _, name := range names {
		if found, err := runner.LookPath(name); err == nil {
			return found, nil
		}
	}
	return "", errors.New("no PowerShell was found on PATH")
}

// plainArgument is text that PowerShell takes as written without quotes, so
// that "-Name" still names a parameter.
var plainArgument = regexp.MustCompile(`^[A-Za-z0-9_.\\/:=+-]+$`)

// powershellCall is the PowerShell text that runs a script. Each argument of a
// list is one argument; a single string is PowerShell text.
func powershellCall(path string, args config.ShellArgs) string {
	words := []string{"&", powershellQuote(path)}
	for _, a := range args.Values {
		if args.List && !plainArgument.MatchString(a) {
			a = powershellQuote(a)
		}
		words = append(words, a)
	}
	return strings.Join(words, " ")
}

// powershellQuote quotes s. PowerShell also ends such a string at the curly
// single quotes.
func powershellQuote(s string) string {
	var out strings.Builder
	out.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\'', '‘', '’', '‚', '‛':
			out.WriteRune(r)
		}
		out.WriteRune(r)
	}
	out.WriteByte('\'')
	return out.String()
}

// hostPath makes run.path absolute, from the project.
func (x Executor) hostPath(root, path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := x.Platform.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find the home directory: %w", err)
		}
		return filepath.Join(home, path[1:]), nil
	}
	switch {
	case filepath.IsAbs(path):
		return filepath.Clean(path), nil
	case strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`):
		return filepath.Join(filepath.VolumeName(root)+string(filepath.Separator), path), nil
	default:
		return filepath.Join(root, path), nil
	}
}

// splitWords splits a line as Ruby's Shellwords does, which Vagrant uses: quotes
// and backslashes work as in a POSIX shell, and nothing is expanded.
func splitWords(line string) ([]string, error) {
	var (
		words  []string
		word   strings.Builder
		inWord bool
		quote  rune
		runes  = []rune(line)
	)
	for i := 0; i < len(runes); i++ {
		switch r := runes[i]; {
		case r == 0:
			return nil, errors.New("a NUL character is not accepted")
		case quote == '\'' && r != '\'':
			word.WriteRune(r)
		case quote == '"' && r == '\\' && i+1 < len(runes) && strings.ContainsRune("$`\"\\\n", runes[i+1]):
			i++
			word.WriteRune(runes[i])
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(r)
		case strings.ContainsRune(" \t\n\v\f\r", r):
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		case r == '\\' && i+1 < len(runes):
			i++
			word.WriteRune(runes[i])
			inWord = true
		case r == '\'' || r == '"':
			quote, inWord = r, true
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("a %c quote is not closed", quote)
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, nil
}

// lineWriter says what is written to it one line at a time, so that no secret is
// cut in two where the output of a program happens to be.
type lineWriter struct {
	mu   *sync.Mutex
	say  func(string)
	held []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.held = append(w.held, p...)
	for {
		line, rest, found := bytes.Cut(w.held, []byte("\n"))
		if !found {
			return len(p), nil
		}
		w.say(strings.TrimRight(string(line), "\r"))
		w.held = rest
	}
}

func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.held) > 0 {
		w.say(strings.TrimRight(string(w.held), "\r"))
		w.held = nil
	}
}

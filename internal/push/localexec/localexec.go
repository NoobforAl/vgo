// Package localexec is the "local-exec" push: it runs a script of the user on
// this computer.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package localexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/push"
)

const waitDelay = 10 * time.Second

// Errors this package raises.
var (
	ErrScript = apperr.New("push_local_exec_script",
		"The script of the push cannot be used:\n\n%{path}")
	ErrInterpreter = apperr.New("push_local_exec_interpreter",
		"The push needs the program %{name} to run its script, and it was not found\n"+
			"on PATH. On Windows, \"sh\" comes with Git for Windows: add its \"bin\" directory\n"+
			"to PATH, or use a script ending in .ps1, .cmd or .exe.")
	ErrWSL = apperr.New("push_local_exec_wsl",
		"The script asks for %{name}, and the one on PATH is the launcher of the Windows\n"+
			"Subsystem for Linux, which cannot run a file by its Windows path:\n\n%{path}\n\n"+
			"Put the %{name} of Git for Windows before it on PATH.")
)

// Run runs the script and returns its exit status.
func Run(ctx context.Context, env push.Env, cfg config.LocalExecPush) (status int, err error) {
	var script string
	if inline, ok := cfg.Inline.Get(); ok && strings.TrimSpace(inline) != "" {
		script, err = write(inline)
		if err != nil {
			return 1, err
		}
		defer func() {
			if removeErr := os.Remove(script); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
				err = errors.Join(err, fmt.Errorf("remove the temporary script: %w", removeErr))
			}
		}()
	} else {
		script = env.Path(cfg.Script.V)
	}

	program, args, err := command(env, script)
	if err != nil {
		return 1, err
	}
	res, err := env.Stream(ctx, process.Command{
		Path: program, Args: append(args, cfg.Args.V...), Dir: env.Root, Stdin: env.Stdin,
		// A server the script leaves running must not keep vgo waiting.
		WaitDelay: waitDelay,
	})
	if err != nil {
		return 1, err //nolint:wrapcheck // names the program
	}
	return res.ExitCode, nil
}

// write puts an inline script into a new file only the user can read.
func write(inline string) (name string, err error) {
	f, err := os.CreateTemp("", "vgo-local-exec-*.sh")
	if err != nil {
		return "", fmt.Errorf("make the temporary script: %w", err)
	}
	defer func() {
		if closeErr := f.Close(); err == nil && closeErr != nil {
			err = fmt.Errorf("write the temporary script: %w", closeErr)
		}
		if err != nil {
			_ = os.Remove(f.Name()) // the first error says what failed
		}
	}()
	// A Vagrantfile saved on Windows must not give sh lines ending in "\r".
	if _, err = f.WriteString(strings.ReplaceAll(inline, "\r\n", "\n")); err != nil {
		return "", fmt.Errorf("write the temporary script: %w", err)
	}
	if err = f.Chmod(0o700); err != nil {
		return "", fmt.Errorf("make the temporary script executable: %w", err)
	}
	return f.Name(), nil
}

// command says how to run a script. No file of the user is changed: Vagrant
// makes a script executable first, vgo runs one that is not through its
// interpreter.
func command(env push.Env, script string) (program string, args []string, err error) {
	info, err := os.Stat(script)
	if err != nil || !info.Mode().IsRegular() {
		return "", nil, ErrScript.With("path", script).Wrap(err)
	}
	head, err := start(script)
	if err != nil {
		return "", nil, ErrScript.With("path", script).Wrap(err)
	}
	shebang := interpreter(head)

	if env.Platform.OS != "windows" {
		executable := info.Mode().Perm()&0o111 != 0
		switch {
		case executable && (shebang != nil || bytes.IndexByte(head, 0) >= 0):
			return script, nil, nil
		case shebang != nil:
			return shebang[0], append(shebang[1:], script), nil
		default:
			return "/bin/sh", []string{script}, nil
		}
	}

	switch strings.ToLower(filepath.Ext(script)) {
	case ".exe", ".com", ".bat", ".cmd":
		return script, nil, nil
	case ".ps1":
		program, err = find(env, "powershell")
		return program, []string{"-NoProfile", "-File", script}, err
	}
	name, rest := "sh", []string(nil)
	if shebang != nil {
		name, rest = path.Base(shebang[0]), shebang[1:]
		if name == "env" {
			for len(rest) > 0 && (strings.HasPrefix(rest[0], "-") || strings.Contains(rest[0], "=")) {
				rest = rest[1:]
			}
			if len(rest) == 0 {
				name = "sh"
			} else {
				name, rest = rest[0], rest[1:]
			}
		}
	}
	program, err = find(env, name)
	if err != nil {
		return "", nil, err
	}
	// Git's sh takes a Windows path written with "/".
	return program, append(rest, filepath.ToSlash(script)), nil
}

func find(env push.Env, name string) (string, error) {
	program, err := env.Runner.LookPath(name)
	if err != nil {
		return "", ErrInterpreter.With("name", name).Wrap(err)
	}
	if name == "bash" && strings.Contains(strings.ToLower(filepath.ToSlash(program)), "/windows/system32/") {
		return "", ErrWSL.With("name", name).With("path", program)
	}
	return program, nil
}

// start returns the first bytes of a file.
func start(name string) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, fmt.Errorf("open the script: %w", err)
	}
	defer func() { _ = f.Close() }() // reading only
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("read the script: %w", err)
	}
	return head[:n], nil
}

// interpreter reads a "#!" line, or returns nil.
func interpreter(head []byte) []string {
	rest, ok := bytes.CutPrefix(head, []byte("#!"))
	if !ok {
		return nil
	}
	line, _, _ := bytes.Cut(rest, []byte("\n"))
	fields := strings.Fields(string(line))
	if len(fields) == 0 {
		return nil
	}
	return fields
}

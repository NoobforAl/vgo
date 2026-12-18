// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import (
	"bytes"
	"context"
	"crypto/md5"  // #nosec G501 -- the user's checksum says which hash
	"crypto/sha1" // #nosec G505 -- the user's checksum says which hash
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/download"
)

const (
	defaultUploadPath = "/tmp/vagrant-shell"
	// defaultPowershellArgs is what the configuration gives when unset.
	defaultPowershellArgs = "-ExecutionPolicy Bypass"
	// scriptLimit bounds a script fetched from a URL.
	scriptLimit = 32 << 20
)

var (
	remoteScript = regexp.MustCompile(`(?i)^(ftp|https?):`)
	variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

type checksum struct {
	kind, value string
	hash        func() hash.Hash
}

func checksums(s *config.Shell) []checksum {
	var out []checksum
	for _, c := range []checksum{
		{"md5", s.MD5.V, md5.New},
		{"sha1", s.SHA1.V, sha1.New},
		{"sha256", s.SHA256.V, sha256.New},
		{"sha384", s.SHA384.V, sha512.New384},
		{"sha512", s.SHA512.V, sha512.New},
	} {
		if c.value != "" {
			out = append(out, c)
		}
	}
	return out
}

// checkShell refuses what cannot be done. windows says that the script runs in
// a Windows guest.
func checkShell(p *config.Provisioner, windows bool) error {
	s := p.Shell
	invalid := func(reason string) error {
		return ErrInvalid.With("provisioner", label(p)).With("reason", reason)
	}
	unsupported := func(what, reason string) error {
		return ErrUnsupported.With("provisioner", label(p)).With("what", what).With("reason", reason)
	}
	const windowsOnly = "It applies to Windows guests, which are reached with the winrm communicator."
	if v, ok := s.PowershellArgs.Get(); ok && v != defaultPowershellArgs {
		if !windows {
			return unsupported("powershell_args", windowsOnly)
		}
		if strings.ContainsFunc(v, unicode.IsControl) {
			return invalid("powershell_args must not hold control characters")
		}
	}
	if s.Interactive.V {
		if !windows {
			return unsupported("powershell_elevated_interactive", windowsOnly)
		}
		return unsupported("powershell_elevated_interactive", "vgo runs elevated scripts without a desktop.")
	}
	path, hasPath := s.Path.Get()
	remote := hasPath && remoteScript.MatchString(path)
	if remote && strings.HasPrefix(strings.ToLower(path), "ftp:") {
		return unsupported("a script from an ftp URL", "Use http or https.")
	}
	if !remote && len(checksums(s)) > 0 {
		return unsupported("a checksum for a local or inline script", "It applies to a script given by URL.")
	}
	for _, e := range s.Env.V {
		if !variableName.MatchString(e.Name) {
			return invalid(fmt.Sprintf("%q is not the name of an environment variable", e.Name))
		}
		if strings.ContainsRune(e.Value, 0) {
			return invalid("an environment variable must not hold a NUL character")
		}
	}
	for _, a := range s.Args.V.Values {
		if strings.ContainsRune(a, 0) {
			return invalid("an argument must not hold a NUL character")
		}
	}
	upload := s.UploadPath.V
	switch {
	case strings.ContainsFunc(upload, unicode.IsControl):
		return invalid("upload_path must not hold control characters")
	case strings.HasPrefix(upload, "~"):
		return invalid("upload_path must not start with \"~\"; the script may run as another user")
	case strings.HasSuffix(upload, "/"), windows && strings.HasSuffix(upload, `\`):
		return invalid("upload_path must name a file, not end with a separator")
	}
	if windows {
		return checkWindowsShell(p)
	}
	return nil
}

// shell runs a script, then restarts the machine or the connection when asked.
func (s provisioning) shell(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) error {
	cfg := p.Shell
	if cfg.Sensitive.V && s.Scrubber != nil {
		for _, e := range cfg.Env.V {
			s.Scrubber.Add(e.Value)
		}
	}
	// Before the script, which may count on the restart.
	rebooter, ok := t.Guest.(core.Rebooter)
	if cfg.Reboot.V && !ok {
		return ErrGuest.With("guest", t.Guest.Name()).With("what", "reboot")
	}

	var failed error
	if cfg.Path.State == config.Set || cfg.Inline.State == config.Set {
		script := s.script
		if t.Machine.Config().UsesWinRM() {
			script = s.windowsScript
		}
		failed = script(ctx, t, p)
		// As in Vagrant, a script that failed still leads to the restart.
		if failed != nil && !errors.Is(failed, ErrBadExit) {
			return failed
		}
	}
	switch {
	case cfg.Reboot.V:
		if err := reboot(ctx, t, rebooter); err != nil {
			return errors.Join(failed, err)
		}
	case cfg.Reset.V:
		if err := t.Communicator.Close(); err != nil {
			return errors.Join(failed, fmt.Errorf("reset the connection: %w", err))
		}
	}
	return failed
}

func reboot(ctx context.Context, t core.ProvisionTarget, rebooter core.Rebooter) error {
	t.Machine.UI().Info("Rebooting the machine...")
	if err := rebooter.Reboot(ctx, t.Communicator); err != nil {
		return err //nolint:wrapcheck // the guest says what failed
	}
	if err := t.Communicator.Close(); err != nil {
		return fmt.Errorf("close the connection to the restarting machine: %w", err)
	}
	wait, cancel := context.WithTimeout(ctx, time.Duration(t.Machine.Config().VM.BootTimeout.Or(300))*time.Second)
	defer cancel()
	if err := t.Communicator.WaitReady(wait); err != nil {
		return err //nolint:wrapcheck // the communicator says what failed
	}
	if t.AfterReboot == nil {
		return nil
	}
	return t.AfterReboot(ctx)
}

// content is the script of a provisioner and the name shown for it.
func (s provisioning) content(ctx context.Context, m core.MachineContext, p *config.Provisioner) ([]byte, string, error) {
	cfg := p.Shell
	unavailable := func(reason string) *apperr.Error {
		return ErrScript.With("provisioner", label(p)).With("reason", reason)
	}
	path, hasPath := cfg.Path.Get()
	switch {
	case !hasPath:
		return []byte(cfg.Inline.V), "inline script", nil
	case !remoteScript.MatchString(path):
		file, err := s.hostPath(m.ProjectDir(), path)
		if err != nil {
			return nil, "", err
		}
		body, err := os.ReadFile(file)
		if err != nil {
			return nil, "", unavailable("its file cannot be opened").Wrap(err)
		}
		return body, path, nil
	}

	if s.Fetcher == nil {
		return nil, "", unavailable("vgo was built without downloads")
	}
	body, _, _, err := s.Fetcher.Get(ctx, download.Request{URL: path}, scriptLimit)
	if err != nil {
		return nil, "", err //nolint:wrapcheck // the download says what failed
	}
	for _, c := range checksums(cfg) {
		h := c.hash()
		_, _ = h.Write(body) // hash writes never fail
		if actual := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(actual, c.value) {
			return nil, "", download.ErrChecksum.With("source", path).With("type", c.kind).
				With("expected_checksum", c.value).With("actual_checksum", actual)
		}
	}
	return body, path, nil
}

// unixLines turns the line endings of Windows into those of the guest.
func unixLines(script []byte) []byte {
	script = bytes.ReplaceAll(script, []byte("\r\n"), []byte("\n"))
	if bytes.HasSuffix(script, []byte("\r")) {
		script[len(script)-1] = '\n'
	}
	return script
}

// quote makes s one word of a POSIX shell.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// commandLine runs the uploaded script with its variables and arguments.
func commandLine(cfg *config.Shell, uploaded string) string {
	words := []string{"chmod", "+x", quote(uploaded), "&&"}
	for _, e := range cfg.Env.V {
		words = append(words, e.Name+"="+quote(e.Value))
	}
	words = append(words, quote(uploaded))
	args := cfg.Args.V
	switch {
	case args.List:
		for _, a := range args.Values {
			words = append(words, quote(a))
		}
	case len(args.Values) > 0:
		// One string is shell text, as in Vagrant.
		words = append(words, args.Values...)
	}
	return strings.Join(words, " ")
}

// temporary writes a script to a file of this computer, to be uploaded.
func temporary(body []byte) (name string, err error) {
	f, err := os.CreateTemp("", "vagrant-shell-*")
	if err != nil {
		return "", fmt.Errorf("write the script: %w", err)
	}
	_, err = f.Write(body)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", errors.Join(fmt.Errorf("write the script: %w", err), os.Remove(f.Name()))
	}
	return f.Name(), nil
}

// clearUploadPath removes what an earlier run left, which may be root's. A link
// that another user of the guest put there is removed, not written through.
func clearUploadPath(ctx context.Context, c core.Communicator, uploaded string) error {
	// Where this fails the upload says what is wrong.
	_, err := c.Execute(ctx, core.GuestCommand{Line: "rm -f -- " + quote(uploaded), Sudo: true})
	return err //nolint:wrapcheck // the communicator says what failed
}

// script uploads the script and runs it.
func (s provisioning) script(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) (err error) {
	cfg, ui := p.Shell, t.Machine.UI()
	body, shown, err := s.content(ctx, t.Machine, p)
	if err != nil {
		return err
	}
	if !cfg.Binary.V {
		body = unixLines(body)
	}
	local, err := temporary(body)
	if err != nil {
		return err
	}
	defer func() {
		if removeErr := os.Remove(local); removeErr != nil && err == nil {
			err = fmt.Errorf("remove the copy of the script: %w", removeErr)
		}
	}()

	uploaded := cfg.UploadPath.V
	switch {
	case uploaded == "":
		uploaded = defaultUploadPath
	case !strings.Contains(uploaded, "/"):
		uploaded = "./" + uploaded // the shell would search PATH
	}
	if err = clearUploadPath(ctx, t.Communicator, uploaded); err != nil {
		return err
	}
	if err = t.Communicator.Upload(ctx, local, uploaded); err != nil {
		return err //nolint:wrapcheck // the communicator says what failed
	}
	if name := cfg.Name.V; name != "" {
		shown = "script: " + name
	}
	ui.Detail("Running: " + shown)
	return runScript(ctx, t, commandLine(cfg, uploaded), cfg.Privileged.Or(true))
}

// runScript runs the command of an uploaded script and shows what it says.
func runScript(ctx context.Context, t core.ProvisionTarget, line string, privileged bool) error {
	ui := t.Machine.UI()
	var mu sync.Mutex
	stdout := &lineWriter{mu: &mu, say: ui.Detail}
	stderr := &lineWriter{mu: &mu, say: ui.Detail}
	status, err := t.Communicator.Execute(ctx, core.GuestCommand{
		Line: line, Sudo: privileged, Stdout: stdout, Stderr: stderr,
	})
	stdout.flush()
	stderr.flush()
	if err != nil {
		return err //nolint:wrapcheck // the communicator says what failed
	}
	if status != 0 {
		return ErrBadExit.With("status", status)
	}
	return nil
}

// lineWriter says what is written to it one line at a time.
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

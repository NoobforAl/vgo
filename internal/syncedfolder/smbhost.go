// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package syncedfolder

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/NoobforAl/vgo/internal/process"
)

//go:embed scripts/smb.ps1
var smbScript string

const (
	resultTag = "vgo-result:"
	errorTag  = "vgo-error:"
	// powershell is Windows PowerShell, which has the module of the shares.
	powershell = "powershell.exe"
	// sharing is the program of macOS for shares.
	sharing = "/usr/sbin/sharing"
)

// hostShare is an SMB share of this computer.
type hostShare struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Description string `json:"description"` // Windows only
}

// newShare is a share to make. Only User may use it, where the system can say
// that.
type newShare struct {
	Name string `json:"name"`
	Path string `json:"path"`
	User string `json:"user"`
}

// smbHost makes and removes the shares of this computer.
type smbHost interface {
	list(ctx context.Context) ([]hostShare, error)
	// change removes shares by name and then makes others. mark is how the
	// shares of the machine are told from those of others.
	change(ctx context.Context, mark string, remove []string, create []newShare) error
	// owns reports whether a share vgo recorded is still the one it made.
	owns(share hostShare, mark, path string) bool
	// valid reports whether the name and password are those of an account.
	valid(ctx context.Context, user string, password []byte) (bool, error)
	// options are what a machine needs to mount shares of this system.
	options() []string
}

// smbHost returns the SMB server of this computer, or why there is none.
func (o Options) smbHost() (smbHost, error) {
	no := func(reason string) (smbHost, error) { return nil, ErrSMBNotSupported.With("reason", reason) }
	switch o.Platform.OS {
	case "windows":
		path, err := o.Runner.LookPath(powershell)
		if err != nil {
			return no("Windows PowerShell was not found on this computer.")
		}
		return windowsShares{runner: o.Runner, path: path}, nil
	case darwin:
		if _, err := o.Runner.LookPath(sharing); err != nil {
			return no("the program " + sharing + " was not found on this computer.")
		}
		return darwinShares{runner: o.Runner}, nil
	}
	return no("vgo shares directories over SMB on Windows and macOS only, as Vagrant does.\n" +
		"Use the type \"nfs\", \"virtualbox\" or \"rsync\".")
}

// windowsShares works with the SMB server of Windows. Every value is given to
// the script on its input.
type windowsShares struct {
	runner process.Runner
	path   string
}

// encodeCommand writes a script as -EncodedCommand takes it.
func encodeCommand(text string) string {
	units := utf16.Encode([]rune(text))
	raw := make([]byte, 0, 2*len(units))
	for _, u := range units {
		raw = binary.LittleEndian.AppendUint16(raw, u)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func (w windowsShares) call(ctx context.Context, what string, in, out any) error {
	data, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("write the values for PowerShell: %w", err)
	}
	input := make([]byte, base64.StdEncoding.EncodedLen(len(data)))
	base64.StdEncoding.Encode(input, data)
	clear(data)
	defer clear(input)
	result, err := w.runner.Run(ctx, process.Command{
		Path: w.path,
		Args: []string{
			"-NoLogo", "-NoProfile", "-NonInteractive", "-OutputFormat", "Text",
			"-EncodedCommand", encodeCommand(smbScript),
		},
		Stdin: bytes.NewReader(input),
		// An interrupt lets vgo finish what it is doing with the shares.
		Shield: true,
	})
	if err != nil {
		return fmt.Errorf("%s the SMB shares: %w", what, err)
	}
	failed := func(text string) error { return ErrSMBShare.With("what", what).With("output", text) }
	for line := range bytes.Lines(result.Stdout) {
		line = bytes.TrimSpace(line)
		if text, ok := bytes.CutPrefix(line, []byte(errorTag)); ok {
			var answer struct {
				Message string `json:"message"`
			}
			if err := decodeAnswer(text, &answer); err != nil {
				return failed("the answer of PowerShell cannot be read")
			}
			return failed(strings.TrimSpace(answer.Message))
		}
		if text, ok := bytes.CutPrefix(line, []byte(resultTag)); ok {
			if err := decodeAnswer(text, out); err != nil {
				return failed("the answer of PowerShell cannot be read")
			}
			return nil
		}
	}
	return failed(fmt.Sprintf("PowerShell ended with status %d and gave no answer. %s",
		result.ExitCode, strings.TrimSpace(string(result.Stderr))))
}

func decodeAnswer(text []byte, out any) error {
	data, err := base64.StdEncoding.DecodeString(string(text))
	if err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	return nil
}

func (w windowsShares) list(ctx context.Context) ([]hostShare, error) {
	var out struct {
		Shares []hostShare `json:"shares"`
	}
	err := w.call(ctx, "list", map[string]string{"action": "list"}, &out)
	return out.Shares, err
}

func (w windowsShares) change(ctx context.Context, mark string, remove []string, create []newShare) error {
	in := struct {
		Action string     `json:"action"`
		Mark   string     `json:"mark"`
		Remove []string   `json:"remove"`
		Create []newShare `json:"create"`
	}{"change", mark, append([]string{}, remove...), append([]newShare{}, create...)}
	return w.call(ctx, "change", in, &struct{}{})
}

func (w windowsShares) owns(share hostShare, mark, _ string) bool { return share.Description == mark }

func (w windowsShares) valid(ctx context.Context, user string, password []byte) (bool, error) {
	var out struct {
		Valid bool `json:"valid"`
	}
	in := struct {
		Action   string `json:"action"`
		User     string `json:"user"`
		Password string `json:"password"`
	}{"validate", user, string(password)}
	err := w.call(ctx, "check the account of", in, &out)
	return out.Valid, err
}

// Every Windows with the module of the shares speaks version 3 of the protocol.
// Vagrant asks for 2.0, which cannot tell that somebody changed the versions
// offered.
func (windowsShares) options() []string { return []string{"vers=3.0"} }

// darwinShares works with the SMB server of macOS, whose program needs root.
type darwinShares struct{ runner process.Runner }

func (d darwinShares) run(ctx context.Context, what string, args ...string) (string, error) {
	// sudo asks for the password on the terminal, so it must keep it.
	result, err := d.runner.Run(ctx, process.Command{Path: "/usr/bin/sudo", Args: args})
	if err != nil {
		return "", fmt.Errorf("%s the SMB shares: %w", what, err)
	}
	if result.ExitCode != 0 {
		return "", ErrSMBShare.With("what", what).With("output", output(result))
	}
	return string(result.Stdout), nil
}

func (d darwinShares) list(ctx context.Context) ([]hostShare, error) {
	text, err := d.run(ctx, "list", sharing, "-l")
	return parseSharing(text), err
}

// parseSharing reads "sharing -l": a block for each share that starts with its
// name and path.
func parseSharing(text string) []hostShare {
	var out []hostShare
	for line := range strings.Lines(text) {
		key, value, ok := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		switch {
		case !ok:
		case key == "name":
			out = append(out, hostShare{Name: value})
		case key == "path" && len(out) > 0:
			out[len(out)-1].Path = value
		}
	}
	return out
}

// start turns the SMB server on, as Vagrant does.
func (d darwinShares) start(ctx context.Context) error {
	policy, err := d.runner.Run(ctx, process.Command{Path: "/usr/bin/pwpolicy", Args: []string{"gethashtypes"}})
	if err != nil {
		return fmt.Errorf("ask how macOS keeps passwords: %w", err)
	}
	if policy.ExitCode == 0 && !strings.Contains(string(policy.Stdout), "SMB-NT") {
		return ErrSMBNotSupported.With("reason", "macOS has not stored a password for SMB. Turn on \"Windows File Sharing\" for\n"+
			"your account in System Settings, Sharing, File Sharing, Options.")
	}
	for _, service := range []string{"com.apple.smb.preferences", "com.apple.smbd"} {
		listed, err := d.runner.Run(ctx, process.Command{Path: "/bin/launchctl", Args: []string{"list", service}})
		if err != nil {
			return fmt.Errorf("ask for the SMB server: %w", err)
		}
		if listed.ExitCode == 0 {
			continue
		}
		plist := "/System/Library/LaunchDaemons/" + service + ".plist"
		if _, err := d.run(ctx, "start the server of", "/bin/launchctl", "load", "-w", plist); err != nil {
			return err
		}
	}
	return nil
}

func (d darwinShares) change(ctx context.Context, _ string, remove []string, create []newShare) error {
	if len(create) > 0 {
		if err := d.start(ctx); err != nil {
			return err
		}
	}
	// One that is there already is made again, for its path.
	there, err := d.list(ctx)
	if err != nil {
		return err
	}
	for _, s := range create {
		remove = append(remove, s.Name)
	}
	for _, s := range there {
		for _, name := range remove {
			if s.Name != name {
				continue
			}
			if _, err := d.run(ctx, "remove", sharing, "-r", name); err != nil {
				return err
			}
			break
		}
	}
	for _, s := range create {
		// For SMB only, and not for guests.
		_, err := d.run(ctx, "make", sharing, "-a", s.Path, "-S", s.Name, "-s", "001", "-g", "000", "-n", s.Name)
		if err != nil {
			return err
		}
	}
	return nil
}

func (darwinShares) owns(share hostShare, _, path string) bool { return share.Path == path }

func (darwinShares) valid(context.Context, string, []byte) (bool, error) {
	return true, nil // Vagrant does not check them on macOS either
}

func (darwinShares) options() []string { return []string{"sec=ntlmssp", "nounix", "noperm"} }

// samePath compares two paths of this computer.
func (o Options) samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if o.Platform.OS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

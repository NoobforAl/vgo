// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package autocomplete

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/process"
)

// shell is one shell vgo makes completion for.
type shell struct {
	name   string // as in --bash and "script bash"
	short  string // Vagrant's one-letter flag, or ""
	title  string
	script func(model) string
	// body goes into the profile. It loads the script from vgo each time the
	// shell starts, so it always matches the vgo that runs, plugin commands
	// included.
	body string
}

var shells = []shell{
	{
		name: "bash", short: "b", title: "Bash", script: bashScript,
		body: `if command -v vgo >/dev/null 2>&1; then eval "$(vgo autocomplete script bash)"; fi`,
	},
	{
		name: "zsh", short: "z", title: "Zsh", script: zshScript,
		body: `if (($+commands[vgo])); then eval "$(vgo autocomplete script zsh)"; fi`,
	},
	{
		name: "fish", title: "Fish", script: fishScript,
		body: `if type -q vgo; vgo autocomplete script fish | source; end`,
	},
	{
		name: "powershell", title: "PowerShell", script: powershellScript,
		body: `if (Get-Command vgo -ErrorAction SilentlyContinue) { vgo autocomplete script powershell | Out-String | Invoke-Expression }`,
	},
}

func shellNames() string {
	names := make([]string, len(shells))
	for i, s := range shells {
		names[i] = s.name
	}
	return strings.Join(names, " ")
}

func findShell(name string) (shell, bool) {
	i := slices.IndexFunc(shells, func(s shell) bool { return s.name == name })
	if i < 0 {
		return shell{}, false
	}
	return shells[i], true
}

// target is one profile file of a shell. A shell such as bash has several it
// may use: the first that holds the block, else the first that exists.
type target struct {
	shell      shell
	candidates []string
	// skip says why this profile must not be used, such as a PowerShell that
	// runs no profile scripts.
	skip string
}

// targets returns the profiles of a shell. PowerShell is asked where its
// profile is: Windows may keep Documents elsewhere, such as in OneDrive.
func targets(ctx context.Context, inv *cli.Invocation, s shell) ([]target, error) {
	home := inv.Platform.Getenv("HOME")
	if home == "" {
		var err error
		if home, err = inv.Platform.UserHomeDir(); err != nil {
			return nil, fmt.Errorf("find the home directory: %w", err)
		}
	}
	switch s.name {
	case "bash":
		return []target{{shell: s, candidates: []string{
			filepath.Join(home, ".bashrc"), filepath.Join(home, ".bash_profile"),
		}}}, nil
	case "zsh":
		dir := inv.Platform.Getenv("ZDOTDIR")
		if dir == "" {
			dir = home
		}
		return []target{{shell: s, candidates: []string{filepath.Join(dir, ".zshrc")}}}, nil
	case "fish":
		dir := inv.Platform.Getenv("XDG_CONFIG_HOME")
		if dir == "" {
			dir = filepath.Join(home, ".config")
		}
		return []target{{shell: s, candidates: []string{filepath.Join(dir, "fish", "config.fish")}}}, nil
	}
	return powershellTargets(ctx, inv, s)
}

// powershellQuery prints the profile that every PowerShell host runs, and the
// execution policy, which may forbid running it.
const powershellQuery = "[Console]::OutputEncoding = [Text.Encoding]::UTF8; " +
	"$PROFILE.CurrentUserAllHosts; Get-ExecutionPolicy"

// powershellTargets asks PowerShell 7 (pwsh) and Windows PowerShell where their
// profiles are. A program that is not installed is left out.
func powershellTargets(ctx context.Context, inv *cli.Invocation, s shell) ([]target, error) {
	var out []target
	for _, program := range []string{"pwsh", "powershell"} {
		path, err := inv.Runner.LookPath(program)
		if err != nil {
			continue
		}
		res, err := inv.Runner.Run(ctx, process.Command{
			Path: path,
			Args: []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", powershellQuery},
			// Windows PowerShell started with the module path of PowerShell 7,
			// as when vgo runs in pwsh, cannot load Get-ExecutionPolicy. Empty,
			// each builds its own.
			Env: []string{"PSModulePath="},
		})
		if err != nil {
			return nil, fmt.Errorf("ask %s for its profile: %w", program, err)
		}
		lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(res.Stdout), "\r", "")), "\n")
		if res.ExitCode != 0 || len(lines) < 2 {
			return nil, fmt.Errorf("ask %s for its profile: it exited with status %d and printed %q",
				program, res.ExitCode, strings.TrimSpace(string(res.Stdout)+string(res.Stderr)))
		}
		profile := strings.TrimSpace(lines[len(lines)-2])
		policy := strings.TrimSpace(lines[len(lines)-1])
		if !filepath.IsAbs(profile) {
			return nil, fmt.Errorf("ask %s for its profile: %q is not a full path", program, profile)
		}
		t := target{shell: s, candidates: []string{profile}}
		if policy == "Restricted" || policy == "AllSigned" {
			t.skip = fmt.Sprintf("%s does not run profile scripts: its execution policy is %s. "+
				"See \"Get-Help about_Execution_Policies\".", program, policy)
		}
		out = append(out, t)
	}
	return out, nil
}

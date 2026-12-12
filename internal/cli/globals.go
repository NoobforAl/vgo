// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package cli

import (
	"strings"

	"github.com/NoobforAl/vgo/internal/apperr"
)

// Globals are the flags that apply to every command.
type Globals struct {
	Version, Help, Color, NoColor, MachineReadable, NoTTY, Debug, Timestamp bool
	NoProgress                                                              bool
	LogFile                                                                 string
}

var errLogFileValue = apperr.New(apperr.CodeInvalidOptions,
	"The --log-file option needs a value: --log-file <path> or --log-file=<path>.").
	WithClass("Vagrant::Errors::CLIInvalidOptions")

// ParseGlobal removes the global flags from args, wherever they are before "--",
// and returns what is left. "--" and everything after it are kept as they are.
// "-h" and "--help" are global only before the command name; after it they stay
// for the command. On error the returned Globals still holds the other flags, so
// the error can be shown the way the user asked.
func ParseGlobal(args []string) (Globals, []string, error) {
	var (
		g       Globals
		err     error
		command bool // the command name has been seen
	)
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; arg {
		case "--":
			return g, append(rest, args[i:]...), err
		case "-v", "--version":
			g.Version = true
		case "--color":
			g.Color = true
		case "--no-color":
			g.NoColor = true
		case "--machine-readable":
			g.MachineReadable = true
		case "--no-tty":
			g.NoTTY = true
		case "--no-progress":
			g.NoProgress = true
		case "--debug":
			g.Debug = true
		case "--timestamp":
			g.Timestamp = true
		case "--debug-timestamp":
			g.Debug, g.Timestamp = true, true
		case "--log-file":
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "-") {
				err = errLogFileValue
				continue
			}
			i++
			g.LogFile = args[i]
		default:
			if path, ok := strings.CutPrefix(arg, "--log-file="); ok {
				if path == "" {
					err = errLogFileValue
				}
				g.LogFile = path
				continue
			}
			if !command && (arg == "-h" || arg == "--help") {
				g.Help = true
				continue
			}
			command = command || !strings.HasPrefix(arg, "-")
			rest = append(rest, arg)
		}
	}
	return g, rest, err
}

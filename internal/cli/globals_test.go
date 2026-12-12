// SPDX-License-Identifier: MIT

package cli

import (
	"errors"
	"slices"
	"testing"
)

func TestParseGlobal(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    Globals
		rest    []string
		invalid bool
	}{
		{name: "empty"},
		{name: "command only", args: []string{"up", "web"}, rest: []string{"up", "web"}},
		{
			name: "interleaved",
			args: []string{"--no-color", "box", "--machine-readable", "add", "--force", "x", "--no-tty"},
			want: Globals{NoColor: true, MachineReadable: true, NoTTY: true},
			rest: []string{"box", "add", "--force", "x"},
		},
		{
			name: "color and logging",
			args: []string{"up", "--color", "--debug", "--timestamp"},
			want: Globals{Color: true, Debug: true, Timestamp: true},
			rest: []string{"up"},
		},
		{name: "no progress", args: []string{"box", "--no-progress", "add"}, want: Globals{NoProgress: true}, rest: []string{"box", "add"}},
		{name: "no progress passthrough", args: []string{"ssh", "--", "--no-progress"}, rest: []string{"ssh", "--", "--no-progress"}},
		{name: "debug-timestamp", args: []string{"--debug-timestamp"}, want: Globals{Debug: true, Timestamp: true}},
		{name: "short version", args: []string{"ssh", "-v"}, want: Globals{Version: true}, rest: []string{"ssh"}},
		{name: "long version", args: []string{"--version"}, want: Globals{Version: true}},
		{name: "help before", args: []string{"-h", "up"}, want: Globals{Help: true}, rest: []string{"up"}},
		{name: "help after", args: []string{"up", "--help"}, rest: []string{"up", "--help"}},
		{
			name: "help both",
			args: []string{"--help", "up", "-h"},
			want: Globals{Help: true},
			rest: []string{"up", "-h"},
		},
		{
			name: "passthrough",
			args: []string{"--debug", "ssh", "--", "-v", "--no-color", "-h", "--", "--log-file"},
			want: Globals{Debug: true},
			rest: []string{"ssh", "--", "-v", "--no-color", "-h", "--", "--log-file"},
		},
		{
			name: "log file separate",
			args: []string{"--log-file", "a.log", "-h", "up"},
			want: Globals{LogFile: "a.log", Help: true},
			rest: []string{"up"},
		},
		{
			name: "log file joined",
			args: []string{"up", "--log-file=-odd=name"},
			want: Globals{LogFile: "-odd=name"},
			rest: []string{"up"},
		},
		{name: "log file missing", args: []string{"up", "--log-file"}, rest: []string{"up"}, invalid: true},
		{name: "log file empty", args: []string{"--log-file="}, invalid: true},
		{
			name:    "log file before flag",
			args:    []string{"--log-file", "--debug", "up"},
			want:    Globals{Debug: true},
			rest:    []string{"up"},
			invalid: true,
		},
		{name: "log file before separator", args: []string{"--log-file", "--", "x"}, rest: []string{"--", "x"}, invalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, rest, err := ParseGlobal(tt.args)
			if got := errors.Is(err, ErrInvalidOptions); got != tt.invalid || (err != nil) != tt.invalid {
				t.Fatalf("error = %v, want invalid %v", err, tt.invalid)
			}
			if g != tt.want {
				t.Errorf("globals = %+v, want %+v", g, tt.want)
			}
			if !slices.Equal(rest, tt.rest) {
				t.Errorf("rest = %q, want %q", rest, tt.rest)
			}
		})
	}
}

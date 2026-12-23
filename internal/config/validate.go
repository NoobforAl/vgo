// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// checker collects the problems of one machine.
type checker struct {
	env     *Environment
	machine *Machine
	found   source.Diagnostics
}

// Validate checks every machine and returns all errors and warnings. It reads
// the file system to check that the paths named exist.
func (e *Environment) Validate() source.Diagnostics {
	var out source.Diagnostics
	for _, m := range e.Machines {
		c := &checker{env: e, machine: m}
		if strings.ContainsAny(m.Name, "[]{}/") {
			c.errorf(m.pos, "machine name %q must not contain [ ] { } or /", m.Name)
		}
		if m.Config != nil {
			c.vm(&m.Config.VM)
			c.ssh("ssh", &m.Config.SSH.SSHConnect)
			c.ssh("ssh.default", &m.Config.SSH.Default)
			c.winrm(m.Config)
			c.triggers(m.Config.Trigger)
		}
		// Some checks walk maps, so order by position to be repeatable.
		slices.SortStableFunc(c.found, comparePosition)
		out = append(out, c.found...)
	}
	for _, p := range e.Pushes {
		out = append(out, p.Validate()...)
	}
	return out
}

func comparePosition(a, b source.Diagnostic) int {
	if n := strings.Compare(a.Pos.File, b.Pos.File); n != 0 {
		return n
	}
	if n := a.Pos.Line - b.Pos.Line; n != 0 {
		return n
	}
	if n := a.Pos.Column - b.Pos.Column; n != 0 {
		return n
	}
	return strings.Compare(a.Message, b.Message)
}

func (c *checker) add(severity source.Severity, pos source.Pos, format string, args []any) {
	if pos == (source.Pos{}) {
		pos = c.machine.pos
	}
	c.found = append(c.found, source.Diagnostic{
		Severity: severity, Pos: pos, Machine: c.machine.Name, Message: fmt.Sprintf(format, args...),
	})
}

func (c *checker) errorf(pos source.Pos, format string, args ...any) {
	c.add(source.Error, pos, format, args)
}

// missingf is errorf for a feature of Vagrant that vgo does not have yet.
func (c *checker) missingf(pos source.Pos, format string, args ...any) {
	c.errorf(pos, format, args...)
	c.found[len(c.found)-1].NotImplemented = true
}

func (c *checker) warnf(pos source.Pos, format string, args ...any) {
	c.add(source.Warning, pos, format, args)
}

// expand resolves a path as Ruby's expand_path does from the project root.
func (c *checker) expand(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, ok := c.env.lookupEnv("HOME")
		if !ok || home == "" {
			home, ok = c.env.lookupEnv("USERPROFILE")
		}
		if ok && home != "" {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	switch {
	case filepath.IsAbs(path):
		return path
	case strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`):
		return filepath.VolumeName(c.env.root) + path
	default:
		return filepath.Join(c.env.root, path)
	}
}

func (c *checker) stat(path string) (fs.FileInfo, error) {
	if path == "" {
		return nil, fs.ErrNotExist
	}
	info, err := os.Stat(c.expand(path))
	if err != nil {
		return nil, fmt.Errorf("checking %q: %w", path, err)
	}
	return info, nil
}

func (c *checker) exists(path string) bool {
	_, err := c.stat(path)
	return err == nil
}

func (c *checker) isFile(path string) bool {
	info, err := c.stat(path)
	if err != nil {
		return false
	}
	return info.Mode().IsRegular()
}

func (c *checker) isDir(path string) bool {
	info, err := c.stat(path)
	if err != nil {
		return false
	}
	return info.IsDir()
}

// wantFile reports a setting that names a file which is not there.
func (c *checker) wantFile(v Value[string], name string) {
	if path, ok := v.Get(); ok && !c.isFile(path) {
		c.errorf(v.Pos, "%s: file %q does not exist", name, path)
	}
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	machinesDir = "machines"
	idFile      = "id"
)

// Machine is the data directory of one machine with one provider,
// <project state>/machines/<name>/<provider>. Reading creates nothing.
type Machine struct {
	project        *Project
	name, provider string
}

// MachineRef names a machine that has data on disk.
type MachineRef struct {
	Name, Provider string
}

// Machine returns the data directory of a machine, which may not exist yet.
func (p *Project) Machine(name, provider string) (*Machine, error) {
	for _, n := range []string{name, provider} {
		if err := validName(n); err != nil {
			return nil, err
		}
	}
	return &Machine{project: p, name: name, provider: provider}, nil
}

// Machines returns the machines that have an ID, ordered by name and provider.
func (p *Project) Machines() ([]MachineRef, error) {
	if err := p.Check(); err != nil {
		return nil, err
	}
	dir := filepath.Join(p.Dir(), machinesDir)
	names, err := subdirs(dir)
	if err != nil {
		return nil, err
	}
	var out []MachineRef
	for _, name := range names {
		providers, err := subdirs(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		for _, provider := range providers {
			info, err := os.Stat(filepath.Join(dir, name, provider, idFile))
			if missing(err) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("list machines: %w", err)
			}
			if info.Mode().IsRegular() {
				out = append(out, MachineRef{Name: name, Provider: provider})
			}
		}
	}
	return out, nil
}

// subdirs returns the directories in dir, or none if dir does not exist.
func subdirs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list machines: %w", err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// Name returns the machine name.
func (m *Machine) Name() string { return m.name }

// Provider returns the provider name.
func (m *Machine) Provider() string { return m.provider }

// Dir returns the path of the data directory.
func (m *Machine) Dir() string {
	return filepath.Join(m.project.Dir(), machinesDir, m.name, m.provider)
}

// ID returns the provider's ID of the machine, or "" if it has none.
func (m *Machine) ID() (string, error) {
	data, err := m.ReadFile(idFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

// SetID records the provider's ID of the machine.
func (m *Machine) SetID(id string) error {
	if strings.TrimSpace(id) != id || id == "" {
		return fmt.Errorf("set the ID of machine %q: %q is not an ID", m.name, id)
	}
	return m.WriteFile(idFile, []byte(id))
}

// RemoveID forgets the ID. The rest of the data stays.
func (m *Machine) RemoveID() error { return m.RemoveFile(idFile) }

// ReadFile returns a file of the data directory. A file that does not exist
// gives an error matching fs.ErrNotExist.
func (m *Machine) ReadFile(name string) ([]byte, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	if err := m.project.Check(); err != nil {
		return nil, err
	}
	data, err := readFile(filepath.Join(m.Dir(), name))
	if err != nil {
		return nil, fmt.Errorf("read the data of machine %q: %w", m.name, err)
	}
	return data, nil
}

// WriteFile atomically writes a file of the data directory, readable by the
// owner only.
func (m *Machine) WriteFile(name string, data []byte) error {
	return m.project.root.write(data, name, machinesDir, m.name, m.provider)
}

// RemoveFile removes a file of the data directory, if it exists.
func (m *Machine) RemoveFile(name string) error {
	if err := validName(name); err != nil {
		return err
	}
	if err := m.project.Check(); err != nil {
		return err
	}
	path := filepath.Join(m.Dir(), name)
	if err := retry(func() error { return os.Remove(path) }); ignoreMissing(err) != nil {
		return fmt.Errorf("remove the data of machine %q: %w", m.name, err)
	}
	return nil
}

// Delete removes the data directory, if it exists.
func (m *Machine) Delete() error {
	if err := m.project.Check(); err != nil {
		return err
	}
	if err := retry(func() error { return os.RemoveAll(m.Dir()) }); err != nil {
		return fmt.Errorf("delete the data of machine %q: %w", m.name, err)
	}
	// The directory of the name goes too, unless another provider still uses it.
	parent := filepath.Dir(m.Dir())
	entries, err := os.ReadDir(parent)
	if errors.Is(err, fs.ErrNotExist) || len(entries) > 0 {
		return nil
	}
	if err == nil {
		err = os.Remove(parent)
	}
	if ignoreMissing(err) != nil {
		return fmt.Errorf("delete the data of machine %q: %w", m.name, err)
	}
	return nil
}

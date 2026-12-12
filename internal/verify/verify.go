// Package verify checks that vgo's files on disk agree with each other. It only
// reads.
package verify

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/state"
)

// Finding is one thing that is not as it should be.
type Finding struct {
	// Failed marks data that is broken or contradicts other data. Otherwise the
	// finding is leftover data that does no harm.
	Failed  bool
	Message string
}

const (
	machinesDir   = "machines"
	idFile        = "id"
	indexUUIDFile = "index_uuid"
)

// Layout checks the state directory of a project against the machines its
// configuration defines.
func Layout(project *state.Project, defined []string) ([]Finding, error) {
	if err := project.Check(); err != nil {
		return []Finding{{Failed: true, Message: err.Error()}}, nil
	}
	var found []Finding
	dir := filepath.Join(project.Dir(), machinesDir)
	names, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", dir, err)
	}
	for _, name := range names {
		if !name.IsDir() {
			found = append(found, Finding{Message: filepath.Join(dir, name.Name()) + " is not a machine directory"})
			continue
		}
		if !slices.Contains(defined, name.Name()) {
			found = append(found, Finding{Message: fmt.Sprintf("machine %q has data in %s but the configuration does not define it", name.Name(), dir)})
		}
	}
	machines, err := project.Machines()
	if err != nil {
		return nil, fmt.Errorf("list machines: %w", err)
	}
	for _, ref := range machines {
		machine, err := project.Machine(ref.Name, ref.Provider)
		if err != nil {
			return nil, fmt.Errorf("open machine %s: %w", ref.Name, err)
		}
		id, err := machine.ID()
		if err != nil {
			return nil, fmt.Errorf("read the id of %s: %w", ref.Name, err)
		}
		if id == "" {
			found = append(found, Finding{Failed: true, Message: fmt.Sprintf("machine %q (%s): the id file is empty", ref.Name, ref.Provider)})
		}
	}
	return found, nil
}

// Index checks that every machine in the global index is still on disk.
func Index(home *state.Home) ([]Finding, error) {
	if err := home.Check(); err != nil {
		return []Finding{{Failed: true, Message: err.Error()}}, nil
	}
	entries, err := home.Index().List()
	if err != nil {
		return []Finding{{Failed: true, Message: "the machine index cannot be read: " + err.Error()}}, nil
	}
	var found []Finding
	for _, e := range entries {
		label := fmt.Sprintf("index entry %s (%q, %s)", e.ID, e.Name, e.Provider)
		// The index is a file anyone could have edited.
		if !filepath.IsAbs(e.DotfileDir) || !filepath.IsLocal(e.Name) || !filepath.IsLocal(e.Provider) {
			found = append(found, Finding{Failed: true, Message: label + " holds an unusable path"})
			continue
		}
		dir := filepath.Join(e.DotfileDir, machinesDir, e.Name, e.Provider)
		id, err := readTrimmed(filepath.Join(dir, idFile))
		if err != nil {
			return nil, err
		}
		if id == "" {
			found = append(found, Finding{Message: fmt.Sprintf("%s is stale: there is no machine in %s", label, dir)})
			continue
		}
		uuid, err := readTrimmed(filepath.Join(dir, indexUUIDFile))
		if err != nil {
			return nil, err
		}
		if uuid != e.ID {
			found = append(found, Finding{Failed: true, Message: fmt.Sprintf("%s: %s belongs to entry %q", label, dir, uuid)})
		}
	}
	return found, nil
}

// Indexed checks that every machine of a project is in the global index.
func Indexed(home *state.Home, project *state.Project) ([]Finding, error) {
	for _, check := range []func() error{home.Check, project.Check} {
		if err := check(); err != nil {
			return []Finding{{Failed: true, Message: err.Error()}}, nil
		}
	}
	machines, err := project.Machines()
	if err != nil {
		return nil, fmt.Errorf("list machines: %w", err)
	}
	var found []Finding
	for _, ref := range machines {
		machine, err := project.Machine(ref.Name, ref.Provider)
		if err != nil {
			return nil, fmt.Errorf("open machine %s: %w", ref.Name, err)
		}
		uuid, err := readTrimmed(filepath.Join(machine.Dir(), indexUUIDFile))
		if err != nil {
			return nil, err
		}
		known := false
		if uuid != "" {
			// An index that cannot be read is reported by Index.
			_, known, err = home.Index().Get(uuid)
			if err != nil {
				return found, nil //nolint:nilerr // reported by Index
			}
		}
		if !known {
			found = append(found, Finding{Failed: true, Message: fmt.Sprintf("machine %q (%s) is not in the machine index", ref.Name, ref.Provider)})
		}
	}
	return found, nil
}

// readTrimmed returns the content of a small file, or "" if there is none.
func readTrimmed(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return strings.TrimSpace(string(data)), nil
}

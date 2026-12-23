// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package state

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	indexVersion = 1
	indexName    = "index"
	idBytes      = 16
	minPrefix    = 7
)

// Entry is one machine in the global index.
type Entry struct {
	// ID is 32 hex characters, assigned by Index.Set.
	ID       string `json:"-"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	State    string `json:"state"`
	// ProjectDir is the directory of the Vagrantfile and DotfileDir the
	// project state directory.
	ProjectDir      string    `json:"project_dir"`
	DotfileDir      string    `json:"dotfile_dir"`
	VagrantfileName string    `json:"vagrantfile_name"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// MachineID returns the provider's ID of the machine, or "" when it no longer
// exists. It is an error when the project cannot be looked at, such as on a
// drive that is not there.
func (e Entry) MachineID() (string, error) {
	if _, err := os.Stat(e.DotfileDir); err != nil {
		return "", fmt.Errorf("look at the project of machine %q: %w", e.Name, err)
	}
	data, err := readFile(filepath.Join(e.DotfileDir, machinesDir, e.Name, e.Provider, idFile))
	if err = ignoreMissing(err); err != nil {
		return "", fmt.Errorf("read the ID of machine %q: %w", e.Name, err)
	}
	return strings.TrimSpace(string(data)), nil
}

type indexData struct {
	Version  int              `json:"version"`
	Machines map[string]Entry `json:"machines"`
}

// Index is the list of all machines of all projects, in
// data/machine-index of the home.
type Index struct{ home *Home }

// Index returns the machine index of the home.
func (h *Home) Index() *Index { return &Index{home: h} }

func (x *Index) dir() string { return filepath.Join(x.home.Dir(), "data", "machine-index") }

// Set adds e, or replaces the entry with its ID. It returns the stored entry,
// with its ID and update time.
func (x *Index) Set(ctx context.Context, e Entry) (Entry, error) {
	if e.ID != "" && !validID(e.ID) {
		return Entry{}, fmt.Errorf("save machine %q: %q is not an index ID", e.Name, e.ID)
	}
	err := x.update(ctx, func(machines map[string]Entry) error {
		for e.ID == "" {
			raw := make([]byte, idBytes)
			if _, err := rand.Read(raw); err != nil {
				return fmt.Errorf("make an index ID: %w", err)
			}
			if _, used := machines[hex.EncodeToString(raw)]; !used {
				e.ID = hex.EncodeToString(raw)
			}
		}
		e.UpdatedAt = time.Now().UTC()
		machines[e.ID] = e
		return nil
	})
	if err != nil {
		return Entry{}, err
	}
	return e, nil
}

// Delete removes the entry with exactly this ID, if there is one.
func (x *Index) Delete(ctx context.Context, id string) error {
	// Looking first keeps a delete of nothing from writing.
	machines, err := x.load()
	if err != nil {
		return err
	}
	if _, ok := machines[id]; !ok {
		return nil
	}
	return x.update(ctx, func(machines map[string]Entry) error {
		delete(machines, id)
		return nil
	})
}

// Get returns the entry whose ID is id, or else the only one whose ID starts
// with it, if id has at least 7 characters.
func (x *Index) Get(id string) (Entry, bool, error) {
	machines, err := x.load()
	if err != nil {
		return Entry{}, false, err
	}
	if e, ok := machines[id]; ok {
		return e, true, nil
	}
	if len(id) < minPrefix {
		return Entry{}, false, nil
	}
	var found []Entry
	for key, e := range machines {
		if strings.HasPrefix(key, id) {
			found = append(found, e)
		}
	}
	switch len(found) {
	case 0:
		return Entry{}, false, nil
	case 1:
		return found[0], true, nil
	default:
		return Entry{}, false, ErrAmbiguousID.With("id", id)
	}
}

// List returns all entries, ordered by ID.
func (x *Index) List() ([]Entry, error) {
	machines, err := x.load()
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(machines))
	for _, id := range slices.Sorted(maps.Keys(machines)) {
		out = append(out, machines[id])
	}
	return out, nil
}

// update changes the index under its lock.
func (x *Index) update(ctx context.Context, change func(map[string]Entry) error) (err error) {
	dir, err := x.home.root.ensure("data", "machine-index")
	if err != nil {
		return err
	}
	lock, err := lockFile(ctx, filepath.Join(dir, indexName+".lock"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Unlock()) }()

	machines, err := x.load()
	if err != nil {
		return err
	}
	if err = change(machines); err != nil {
		return err
	}
	data, err := json.Marshal(indexData{Version: indexVersion, Machines: machines})
	if err != nil {
		return fmt.Errorf("encode the machine index: %w", err)
	}
	return x.home.root.write(data, indexName, "data", "machine-index")
}

// load reads the index. It needs no lock, as the file is replaced atomically.
func (x *Index) load() (map[string]Entry, error) {
	if err := x.home.Check(); err != nil {
		return nil, err
	}
	path := filepath.Join(x.dir(), indexName)
	raw, err := readFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]Entry{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the machine index: %w", err)
	}
	corrupt := ErrCorruptIndex.With("path", path)

	var head struct {
		Version int `json:"version"`
	}
	if err = json.Unmarshal(raw, &head); err != nil {
		return nil, corrupt.With("reason", "it is not valid JSON").Wrap(err)
	}
	if head.Version != indexVersion {
		return nil, corrupt.With("reason", fmt.Sprintf(
			"it has format version %d and this vgo reads version %d", head.Version, indexVersion))
	}

	// A field this version does not know would be lost on the next save.
	var data indexData
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&data); err != nil {
		return nil, corrupt.With("reason", "it does not have the expected fields").Wrap(err)
	}
	if data.Machines == nil {
		return nil, corrupt.With("reason", "it has no list of machines")
	}
	for id, e := range data.Machines {
		if !validID(id) {
			return nil, corrupt.With("reason", fmt.Sprintf("%q is not a machine ID", id))
		}
		e.ID = id
		data.Machines[id] = e
	}
	return data.Machines, nil
}

func validID(id string) bool {
	raw, err := hex.DecodeString(id)
	return err == nil && len(raw) == idBytes && strings.ToLower(id) == id
}

package box

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// Finding is one thing about an installed box that is not as it was.
type Finding struct {
	Path    string // slash separated, inside the box
	Problem string
}

// Verify checks an installed box: its metadata.json and every file against the
// checksums recorded when it was added. It only reads. No finding means that
// the box is intact.
func (s *Store) Verify(ctx context.Context, b Box) (found []Finding, err error) {
	dir, err := s.boxPath(b)
	if err != nil {
		return nil, err
	}
	if err = s.home.Check(); err != nil {
		return nil, fmt.Errorf("verify box %s: %w", b.Name, err)
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound.With("name", b.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("verify box %s: %w", b.Name, err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()

	report := func(path, problem string) { found = append(found, Finding{path, problem}) }
	b.Dir = dir
	if meta, failed := b.Metadata(); failed != nil {
		report(metadataFile, failed.Error())
	} else if provider, _ := meta["provider"].(string); provider != b.Provider {
		report(metadataFile, fmt.Sprintf("it says the provider is %q, but the box is stored for %q", provider, b.Provider))
	}

	var record checksums
	data, err := root.ReadFile(checksumsFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		report(checksumsFile, "no checksums are recorded, so the files cannot be checked; add the box again")
		return found, nil
	case err != nil:
		return nil, fmt.Errorf("verify box %s: %w", b.Name, err)
	}
	if bad := json.Unmarshal(data, &record); bad != nil || record.Version != 1 || len(record.Files) == 0 {
		report(checksumsFile, "the record of checksums cannot be read")
		return found, nil
	}
	for _, name := range slices.Sorted(maps.Keys(record.Files)) {
		if stopped := ctx.Err(); stopped != nil {
			return nil, fmt.Errorf("verify box %s: %w", b.Name, stopped)
		}
		if problem := checkFile(ctx, root, name, record.Files[name]); problem != "" {
			report(name, problem)
		}
	}
	extra, err := unrecorded(dir, record)
	if err != nil {
		return nil, fmt.Errorf("verify box %s: %w", b.Name, err)
	}
	for _, name := range extra {
		report(name, "it was not part of the box")
	}
	return found, nil
}

// checkFile returns what is wrong with one recorded file, or "".
func checkFile(ctx context.Context, root *os.Root, name string, want fileRecord) string {
	f, err := root.Open(filepath.FromSlash(name))
	if errors.Is(err, fs.ErrNotExist) {
		return "it is missing"
	}
	if err != nil {
		return "it cannot be read: " + err.Error()
	}
	h := sha256.New()
	n, err := io.Copy(h, contextReader{ctx, f})
	if failed := errors.Join(err, f.Close()); failed != nil {
		return "it cannot be read: " + failed.Error()
	}
	if n != want.Size || hex.EncodeToString(h.Sum(nil)) != want.SHA256 {
		return "it has changed"
	}
	return ""
}

// ownFile reports whether vgo itself put the file into a box directory.
func ownFile(name string) bool {
	return name == checksumsFile || name == updateCheckFile || name == MasterFile
}

// boxFiles returns the files of a box directory, slash separated and sorted,
// without vgo's own.
func boxFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return fmt.Errorf("list %s: %w", dir, err)
		}
		if !ownFile(rel) {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", dir, err)
	}
	return files, nil
}

func unrecorded(dir string, record checksums) ([]string, error) {
	files, err := boxFiles(dir)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(files, func(name string) bool {
		_, ok := record.Files[name]
		return ok
	}), nil
}

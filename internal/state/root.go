package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/platform"
)

const markerContent = "{\"version\":1}\n"

// root is a state directory behind the ownership guard.
type root struct {
	dir    string // absolute
	source string // the variable that chose dir, or "default"
	refuse *apperr.Error
}

// Home is the global state directory.
type Home struct{ root root }

// NewHome returns the global state directory chosen by the environment. It reads
// and writes nothing.
func NewHome(p platform.Platform) (*Home, error) {
	dir, source, err := HomeDir(p)
	if err != nil {
		return nil, err
	}
	return &Home{root{dir: dir, source: source, refuse: ErrHomeNotAccessible}}, nil
}

// Dir returns the absolute path of the directory, which may not exist yet.
func (h *Home) Dir() string { return h.root.dir }

// Ensure creates the directory elem inside the home, after checking that vgo
// owns the home, and returns its path. With no elem it prepares the home itself.
func (h *Home) Ensure(elem ...string) (string, error) { return h.root.ensure(elem...) }

// Check reports whether the home may be read: it is vgo's or does not hold
// anything yet. It writes nothing.
func (h *Home) Check() error {
	_, err := h.root.check()
	return err
}

// Project is the state directory of one project.
type Project struct {
	root       root
	projectDir string
}

// NewProject returns the state directory of the project in projectDir. It reads
// and writes nothing.
func NewProject(p platform.Platform, projectDir string) (*Project, error) {
	if projectDir == "" {
		return nil, errors.New("open the project state: no project directory")
	}
	projectDir, err := filepath.Abs(projectDir)
	if err != nil {
		return nil, fmt.Errorf("resolve the project directory: %w", err)
	}
	name, source := DotfileName(p)
	dir := name
	switch {
	case filepath.IsAbs(name), filepath.VolumeName(name) != "":
	case os.IsPathSeparator(name[0]):
		dir = filepath.VolumeName(projectDir) + name
	default:
		dir = filepath.Join(projectDir, name)
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return nil, fmt.Errorf("resolve %s: %w", source, err)
	}
	return &Project{
		root:       root{dir: dir, source: source, refuse: ErrDataNotAccessible},
		projectDir: projectDir,
	}, nil
}

// Dir returns the absolute path of the state directory, which may not exist yet.
func (p *Project) Dir() string { return p.root.dir }

// ProjectDir returns the absolute path of the project.
func (p *Project) ProjectDir() string { return p.projectDir }

// Ensure is Home.Ensure for the project state directory.
func (p *Project) Ensure(elem ...string) (string, error) { return p.root.ensure(elem...) }

// Check is Home.Check for the project state directory.
func (p *Project) Check() error {
	_, err := p.root.check()
	return err
}

// fail reports that the directory cannot be used.
func (r root) fail(reason string, cause error) error {
	source := r.source
	if source == "default" {
		source = "the default location"
	}
	return r.refuse.With("path", r.dir).With("source", source).With("reason", reason).Wrap(cause)
}

// check applies the ownership guard. It only reads.
func (r root) check() (Inspection, error) {
	in, err := Inspect(r.dir)
	if err != nil {
		return in, r.fail("it cannot be inspected", err)
	}
	if !in.Writable() {
		return in, r.fail("it is "+in.Status.String(), nil)
	}
	return in, nil
}

// ensure guards the root, marks it as vgo's and creates the directory elem in it.
func (r root) ensure(elem ...string) (string, error) {
	for _, name := range elem {
		if err := validName(name); err != nil {
			return "", err
		}
	}
	in, err := r.check()
	if err != nil {
		return "", err
	}
	// Resolved, so that a link to a directory that does not exist yet works.
	if err := os.MkdirAll(in.Resolved, 0o700); err != nil {
		return "", r.fail("it cannot be created", err)
	}
	// The marker must be the first thing in the directory, so it cannot go
	// through a temporary file: another process would see a foreign directory.
	// Only its presence matters.
	if err := createMarker(filepath.Join(in.Resolved, MarkerName)); err != nil {
		return "", r.fail("it is not writable", err)
	}
	dir := filepath.Join(append([]string{r.dir}, elem...)...)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", r.fail("it is not writable", err)
	}
	return dir, nil
}

func createMarker(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("create the marker: %w", err)
	}
	_, writeErr := f.WriteString(markerContent)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("write the marker: %w", err)
	}
	return nil
}

// write atomically replaces the file name in the directory elem of the root.
func (r root) write(data []byte, name string, elem ...string) error {
	if err := validName(name); err != nil {
		return err
	}
	dir, err := r.ensure(elem...)
	if err != nil {
		return err
	}
	if err := WriteFileAtomic(filepath.Join(dir, name), data, 0o600); err != nil {
		return r.fail("it is not writable", err)
	}
	return nil
}

// validName rejects anything that is not one plain path element.
func validName(name string) error {
	bad := name == "." || !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\\x00")
	// Windows drops trailing dots and spaces, and a colon names a stream.
	if runtime.GOOS == "windows" {
		bad = bad || strings.ContainsRune(name, ':') || strings.TrimRight(name, ". ") != name
	}
	if bad {
		return ErrInvalidName.With("name", name)
	}
	return nil
}

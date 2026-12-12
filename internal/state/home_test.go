package state

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/NoobforAl/vgo/internal/platform"
)

func env(vars map[string]string) platform.Platform {
	return platform.Platform{
		LookupEnv: func(key string) (string, bool) {
			v, ok := vars[key]
			return v, ok
		},
		UserHomeDir: func() (string, error) { return "", errors.New("no home directory") },
	}
}

// tempDir is t.TempDir with a removal that waits for Windows to let go of
// files that were just written.
func tempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() {
		if err := retry(func() error { return os.RemoveAll(dir) }); err != nil {
			t.Error(err)
		}
	})
	return dir
}

func newHome(t *testing.T, dir string) *Home {
	t.Helper()
	h, err := NewHome(env(map[string]string{"VGO_HOME": dir}))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func newProject(t *testing.T, dir string) *Project {
	t.Helper()
	p, err := NewProject(env(nil), dir)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func newMachine(t *testing.T, p *Project, name, provider string) *Machine {
	t.Helper()
	m, err := p.Machine(name, provider)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// relative lists everything under root as slash-separated relative paths.
func relative(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		rel, err := filepath.Rel(root, path)
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReadingCreatesNothing(t *testing.T) {
	base := tempDir(t)
	home := newHome(t, filepath.Join(base, "home"))
	project := newProject(t, filepath.Join(base, "project"))
	m := newMachine(t, project, "web", "docker")

	if id, err := m.ID(); id != "" || err != nil {
		t.Errorf("ID: %q, %v", id, err)
	}
	if _, err := m.ReadFile("box_meta"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadFile: %v", err)
	}
	if list, err := project.Machines(); len(list) != 0 || err != nil {
		t.Errorf("Machines: %v, %v", list, err)
	}
	index := home.Index()
	if list, err := index.List(); len(list) != 0 || err != nil {
		t.Errorf("List: %v, %v", list, err)
	}
	if _, ok, err := index.Get("0123456789"); ok || err != nil {
		t.Errorf("Get: %v, %v", ok, err)
	}
	err := errors.Join(home.Check(), project.Check(), m.RemoveID(), m.RemoveFile("box_meta"), m.Delete(),
		index.Delete(t.Context(), strings.Repeat("a", 32)))
	if err != nil {
		t.Error(err)
	}
	if got := relative(t, base); len(got) != 0 {
		t.Errorf("created %v", got)
	}
}

func TestWritingCreatesOnlyWhatIsNeeded(t *testing.T) {
	base := tempDir(t)
	project := newProject(t, base)
	m := newMachine(t, project, "web", "docker")
	if err := m.SetID("abc"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		".vgo", ".vgo/machines", ".vgo/machines/web", ".vgo/machines/web/docker",
		".vgo/machines/web/docker/id", ".vgo/" + MarkerName,
	}
	if got := relative(t, base); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	home := newHome(t, filepath.Join(base, "home"))
	dir, err := home.Ensure("tmp")
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(base, "home", "tmp") {
		t.Errorf("Ensure returned %s", dir)
	}
	if got, want := relative(t, home.Dir()), []string{"tmp", MarkerName}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestRefusesDirectoriesThatAreNotVgos(t *testing.T) {
	for name, files := range map[string][]string{
		"vagrant home":    {"setup_version"},
		"vagrant project": {"rgloader/loader.rb", "machines/web/docker/id"},
		"marked vagrant":  {"setup_version", MarkerName},
		"foreign":         {"machines/web/docker/id"},
		"a file":          nil,
	} {
		t.Run(name, func(t *testing.T) {
			base := tempDir(t)
			dir := filepath.Join(base, "state")
			for _, f := range files {
				write(t, dir, f)
			}
			if files == nil {
				write(t, base, "state")
			}
			before := tree(t, base)

			vars := map[string]string{"VAGRANT_HOME": dir, "VAGRANT_DOTFILE_PATH": dir}
			home, err := NewHome(env(vars))
			if err != nil {
				t.Fatal(err)
			}
			project, err := NewProject(env(vars), base)
			if err != nil {
				t.Fatal(err)
			}
			m := newMachine(t, project, "web", "docker")

			check := func(op string, err, want error, variable string) {
				t.Helper()
				if !errors.Is(err, want) {
					t.Errorf("%s: %v", op, err)
					return
				}
				for _, part := range []string{dir, variable} {
					if !strings.Contains(err.Error(), part) {
						t.Errorf("%s: %q does not name %q", op, err, part)
					}
				}
			}
			homeErr := func(op string, err error) { t.Helper(); check(op, err, ErrHomeNotAccessible, "VAGRANT_HOME") }
			dataErr := func(op string, err error) {
				t.Helper()
				check(op, err, ErrDataNotAccessible, "VAGRANT_DOTFILE_PATH")
			}

			_, err = home.Ensure("tmp")
			homeErr("Ensure", err)
			_, err = home.TryLock("boxes")
			homeErr("TryLock", err)
			_, err = home.Index().Set(t.Context(), Entry{Name: "web"})
			homeErr("Set", err)
			_, err = home.Index().List()
			homeErr("List", err)
			// Reading Vagrant's machine ID would hand vgo a machine it does not own.
			_, err = m.ID()
			dataErr("ID", err)
			_, err = project.Machines()
			dataErr("Machines", err)
			dataErr("SetID", m.SetID("x"))
			dataErr("RemoveID", m.RemoveID())
			dataErr("Delete", m.Delete())

			if after := tree(t, base); !slices.Equal(after, before) {
				t.Errorf("changed the directory: %v, was %v", after, before)
			}
		})
	}
}

func TestConcurrentFirstWrites(t *testing.T) {
	base := tempDir(t)
	var wg sync.WaitGroup
	for i := range 20 {
		name := "m" + string(rune('a'+i))
		wg.Go(func() {
			// A handle each, as separate processes would have.
			project, err := NewProject(env(nil), base)
			if err != nil {
				t.Error(err)
				return
			}
			m, err := project.Machine(name, "docker")
			if err != nil {
				t.Error(err)
				return
			}
			if err := m.SetID(name); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	list, err := newProject(t, base).Machines()
	if err != nil || len(list) != 20 {
		t.Errorf("got %d machines, %v", len(list), err)
	}
}

func TestMachineData(t *testing.T) {
	base := tempDir(t)
	project := newProject(t, base)
	docker := newMachine(t, project, "web", "docker")
	vbox := newMachine(t, project, "web", "virtualbox")
	if vbox.Name() != "web" || vbox.Provider() != "virtualbox" {
		t.Errorf("got %s/%s", vbox.Name(), vbox.Provider())
	}

	for _, id := range []string{"first", "second"} {
		if err := docker.SetID(id); err != nil {
			t.Fatal(err)
		}
		if got, err := docker.ID(); got != id || err != nil {
			t.Errorf("ID: %q, %v", got, err)
		}
	}
	if err := docker.SetID(""); err == nil {
		t.Error("an empty ID was stored")
	}
	if err := vbox.WriteFile("private_key", []byte("key")); err != nil {
		t.Fatal(err)
	}
	if data, err := vbox.ReadFile("private_key"); string(data) != "key" || err != nil {
		t.Errorf("ReadFile: %q, %v", data, err)
	}
	// Without an ID a machine does not count as existing.
	want := []MachineRef{{Name: "web", Provider: "docker"}}
	if list, err := project.Machines(); !slices.Equal(list, want) || err != nil {
		t.Errorf("Machines: %v, %v", list, err)
	}
	if err := vbox.RemoveFile("private_key"); err != nil {
		t.Fatal(err)
	}
	if _, err := vbox.ReadFile("private_key"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("after RemoveFile: %v", err)
	}
	if err := docker.Delete(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(vbox.Dir()); err != nil {
		t.Errorf("Delete removed another provider: %v", err)
	}
	if err := vbox.Delete(); err != nil {
		t.Fatal(err)
	}
	if got, want := relative(t, project.Dir()), []string{"machines", MarkerName}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestRejectsEscapingNames(t *testing.T) {
	base := tempDir(t)
	project := newProject(t, base)
	m := newMachine(t, project, "web", "docker")
	home := newHome(t, filepath.Join(base, "home"))

	bad := []string{"", ".", "..", "a/b", `a\b`, "../x", base, "a\x00b"}
	if runtime.GOOS == "windows" {
		bad = append(bad, "C:x", "id:stream", ".. ", "web.", "NUL")
	}
	for _, name := range bad {
		_, errName := project.Machine(name, "docker")
		_, errProvider := project.Machine("web", name)
		_, errRead := m.ReadFile(name)
		_, errEnsure := home.Ensure(name)
		for op, err := range map[string]error{
			"name": errName, "provider": errProvider, "read": errRead, "ensure": errEnsure,
			"write": m.WriteFile(name, nil), "remove": m.RemoveFile(name),
		} {
			if !errors.Is(err, ErrInvalidName) {
				t.Errorf("%s %q: %v", op, name, err)
			}
		}
	}
	if _, err := home.TryLock("../x"); !errors.Is(err, ErrInvalidName) {
		t.Errorf("lock: %v", err)
	}
	if got := relative(t, base); len(got) != 0 {
		t.Errorf("created %v", got)
	}
}

func TestProjectDirectory(t *testing.T) {
	base := tempDir(t)
	abs := filepath.Join(base, "elsewhere")
	own := newProject(t, base)
	if dir, err := own.Ensure("tmp"); dir != filepath.Join(own.Dir(), "tmp") || err != nil || own.ProjectDir() != base {
		t.Errorf("Ensure: %s, %v in %s", dir, err, own.ProjectDir())
	}
	for value, want := range map[string]string{
		"":      filepath.Join(base, "p", DefaultDotfileName),
		"state": filepath.Join(base, "p", "state"),
		abs:     abs,
	} {
		p, err := NewProject(env(map[string]string{"VGO_DOTFILE_PATH": value}), filepath.Join(base, "p"))
		if err != nil {
			t.Fatal(err)
		}
		if p.Dir() != want {
			t.Errorf("%q: got %s, want %s", value, p.Dir(), want)
		}
	}
	if _, err := NewProject(env(nil), ""); err == nil {
		t.Error("accepted an empty project directory")
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "file")
	values := []string{strings.Repeat("a", 4096), strings.Repeat("b", 8192)}
	if err := WriteFileAtomic(path, []byte(values[0]), 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for range 25 {
				if err := WriteFileAtomic(path, []byte(values[i%2]), 0o600); err != nil {
					t.Error(err)
					return
				}
				data, err := readFile(path)
				if err != nil || !slices.Contains(values, string(data)) {
					t.Errorf("read %d bytes, %v", len(data), err)
					return
				}
			}
		})
	}
	wg.Wait()
	if got := relative(t, dir); !slices.Equal(got, []string{"file"}) {
		t.Errorf("left %v", got)
	}

	// A failed write leaves no temporary file behind.
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "sub/x")
	if err := WriteFileAtomic(filepath.Join(dir, "sub"), nil, 0o600); err == nil {
		t.Error("replaced a directory")
	}
	if got := relative(t, dir); !slices.Equal(got, []string{"file", "sub", "sub/x"}) {
		t.Errorf("left %v", got)
	}
}

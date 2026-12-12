package state

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestIndex(t *testing.T) {
	dir := filepath.Join(tempDir(t), "home")
	index := newHome(t, dir).Index()
	in := Entry{
		Name: "web", Provider: "docker", State: "running",
		ProjectDir: "/p", DotfileDir: "/p/.vgo", VagrantfileName: "Vagrantfile",
	}
	added, err := index.Set(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !validID(added.ID) || added.UpdatedAt.IsZero() {
		t.Fatalf("added %+v", added)
	}
	added.State = "poweroff"
	updated, err := index.Set(t.Context(), added)
	if err != nil {
		t.Fatal(err)
	}

	// A new handle reads what was saved.
	index = newHome(t, dir).Index()
	list, err := index.List()
	if err != nil || len(list) != 1 || list[0] != updated {
		t.Fatalf("List: %+v, %v; want %+v", list, err, updated)
	}
	for _, id := range []string{updated.ID, updated.ID[:7]} {
		if got, ok, err := index.Get(id); !ok || err != nil || got != updated {
			t.Errorf("Get(%s): %+v, %v, %v", id, got, ok, err)
		}
	}
	if _, ok, err := index.Get(updated.ID[:6]); ok || err != nil {
		t.Errorf("a 6 character prefix matched: %v, %v", ok, err)
	}
	if err := index.Delete(t.Context(), updated.ID[:7]); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := index.Get(updated.ID); !ok || err != nil {
		t.Errorf("Delete took a prefix: %v, %v", ok, err)
	}
	if err := index.Delete(t.Context(), updated.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := index.List(); len(list) != 0 || err != nil {
		t.Errorf("after Delete: %v, %v", list, err)
	}
	if _, err := index.Set(t.Context(), Entry{ID: "short"}); err == nil {
		t.Error("accepted a bad ID")
	}
}

func TestIndexPrefix(t *testing.T) {
	index := newHome(t, filepath.Join(tempDir(t), "home")).Index()
	first := "abcdef01" + strings.Repeat("0", 24)
	second := "abcdef02" + strings.Repeat("0", 24)
	for _, id := range []string{first, second} {
		if _, err := index.Set(t.Context(), Entry{ID: id, Name: id[:8]}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := index.Get("abcdef0"); !errors.Is(err, ErrAmbiguousID) {
		t.Errorf("shared prefix: %v", err)
	}
	if got, ok, err := index.Get("abcdef02"); !ok || err != nil || got.ID != second {
		t.Errorf("unique prefix: %+v, %v, %v", got, ok, err)
	}
	if _, ok, err := index.Get("fffffff"); ok || err != nil {
		t.Errorf("unknown prefix: %v, %v", ok, err)
	}
}

func TestIndexConcurrentWriters(t *testing.T) {
	dir := filepath.Join(tempDir(t), "home")
	var wg sync.WaitGroup
	for range 10 {
		h := newHome(t, dir)
		wg.Go(func() {
			for range 5 {
				if _, err := h.Index().Set(t.Context(), Entry{Name: "web"}); err != nil {
					t.Error(err)
					return
				}
				if _, err := h.Index().List(); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	list, err := newHome(t, dir).Index().List()
	if err != nil || len(list) != 50 {
		t.Errorf("got %d entries, %v", len(list), err)
	}
}

func TestIndexNeverReplacesWhatItCannotRead(t *testing.T) {
	id := strings.Repeat("a", 32)
	for name, content := range map[string]string{
		"empty":         "",
		"not JSON":      "{",
		"trailing data": `{"version":1,"machines":{}} x`,
		"newer version": `{"version":2,"machines":{}}`,
		"no version":    `{"machines":{}}`,
		"no machines":   `{"version":1}`,
		"unknown field": `{"version":1,"machines":{"` + id + `":{"extra":1}}}`,
		"bad ID":        `{"version":1,"machines":{"x":{}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHome(t, filepath.Join(tempDir(t), "home"))
			dir, err := h.Ensure("data", "machine-index")
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "index")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			index := h.Index()
			_, setErr := index.Set(t.Context(), Entry{Name: "web"})
			_, listErr := index.List()
			_, _, getErr := index.Get(id)
			for op, err := range map[string]error{
				"Set": setErr, "List": listErr, "Get": getErr, "Delete": index.Delete(t.Context(), id),
			} {
				if !errors.Is(err, ErrCorruptIndex) {
					t.Errorf("%s: %v", op, err)
				}
			}
			data, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(data, []byte(content)) {
				t.Errorf("the index changed to %q, %v", data, err)
			}
		})
	}
}

package box_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/box"
)

func describe(boxes []box.Box) []string {
	var out []string
	for _, b := range boxes {
		out = append(out, strings.Join([]string{b.Name, b.Provider, b.Version, b.Architecture}, " "))
	}
	return out
}

func TestReadingCreatesNothing(t *testing.T) {
	e := newEnv(t)
	boxes, warnings, err := e.store.List()
	if err != nil || boxes != nil || warnings != nil {
		t.Errorf("List = %v, %v, %v", boxes, warnings, err)
	}
	if _, ok, err := e.store.Find(box.Query{Name: "x"}); ok || err != nil {
		t.Errorf("Find = %v, %v", ok, err)
	}
	if _, err := e.store.Select(box.RemoveRequest{Name: "x"}); !errors.Is(err, box.ErrRemoveNotFound) {
		t.Errorf("Select = %v", err)
	}
	gone := box.Box{Name: "x", Version: "1", Provider: "virtualbox"}
	if _, err := e.store.Verify(context.Background(), gone); !errors.Is(err, box.ErrNotFound) {
		t.Errorf("Verify = %v", err)
	}
	if err := e.store.Remove(context.Background(), gone); !errors.Is(err, box.ErrNotFound) {
		t.Errorf("Remove = %v", err)
	}
	if _, err := os.Stat(e.home); err == nil {
		t.Error("reading created the home directory")
	}
}

func TestForeignHomeIsRefused(t *testing.T) {
	e := newEnv(t)
	if err := os.MkdirAll(e.home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.home, "setup_version"), []byte("1.5"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.store.List(); err == nil {
		t.Error("Vagrant's home was listed")
	}
	_, err := e.add(box.AddRequest{Name: "x", Sources: []string{e.boxFile("x.box", plainBox())}})
	if err == nil {
		t.Error("a box was added to Vagrant's home")
	}
	if got := tree(t, e.home); !slices.Equal(got, []string{"setup_version"}) {
		t.Errorf("the home now holds %v", got)
	}
}

func TestListAndFind(t *testing.T) {
	e := newEnv(t)
	e.install("b", "1.0", "virtualbox", "amd64")
	e.install("a", "1.2", "virtualbox", "")
	e.install("a", "1.10", "virtualbox", "arm64")
	e.install("a", "1.9", "hyperv", "amd64")
	e.install("a", "1.9", "virtualbox", "amd64")
	if err := os.MkdirAll(filepath.Join(e.home, "boxes", "a", "junk"), 0o700); err != nil {
		t.Fatal(err)
	}
	boxes, warnings, err := e.store.List()
	want := []string{
		"a hyperv 1.9 amd64", "a virtualbox 1.2 ", "a virtualbox 1.9 amd64", "a virtualbox 1.10 arm64",
		"b virtualbox 1.0 amd64",
	}
	if err != nil || !slices.Equal(describe(boxes), want) {
		t.Errorf("List = %q, %v", describe(boxes), err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "junk") {
		t.Errorf("warnings = %q", warnings)
	}
	for _, b := range boxes {
		if b.MetadataURL == "" {
			t.Errorf("%s has no catalog address", b.Name)
		}
	}

	tests := []struct {
		query box.Query
		want  string // empty for none
	}{
		{box.Query{Name: "a"}, "a hyperv 1.9 amd64"},
		{box.Query{Name: "a", Providers: []string{"virtualbox", "hyperv"}}, "a virtualbox 1.9 amd64"},
		{box.Query{Name: "a", Version: "< 1.9"}, "a virtualbox 1.2 "},
		{box.Query{Name: "a", Version: "~> 1.0, != 1.9"}, "a virtualbox 1.2 "},
		{box.Query{Name: "a", Architecture: "arm64"}, "a virtualbox 1.10 arm64"},
		{box.Query{Name: "a", Architecture: box.ArchNone}, "a virtualbox 1.2 "},
		{box.Query{Name: "a", Version: "= 1.9.0", Providers: []string{"virtualbox"}}, "a virtualbox 1.9 amd64"},
		{box.Query{Name: "a", Version: ">= 2"}, ""},
		{box.Query{Name: "a", Providers: []string{"docker"}}, ""},
		{box.Query{Name: "c"}, ""},
	}
	for _, tt := range tests {
		b, ok, err := e.store.Find(tt.query)
		got := ""
		if ok {
			got = describe([]box.Box{b})[0]
		}
		if err != nil || got != tt.want {
			t.Errorf("Find(%+v) = %q, %v; want %q", tt.query, got, err, tt.want)
		}
	}
	if _, _, err := e.store.Find(box.Query{Name: "a", Version: "~>"}); !errors.Is(err, box.ErrVersionInvalid) {
		t.Errorf("Find with a bad constraint = %v", err)
	}
	e.vars["VAGRANT_HOST_ARCHITECTURE"] = "arm64"
	b, ok, err := e.store.Find(box.Query{Name: "a"})
	if err != nil || !ok || b.Version != "1.10" {
		t.Errorf("Find on arm64 = %+v, %v, %v", b, ok, err)
	}
}

func TestSelectAndRemove(t *testing.T) {
	e := newEnv(t)
	e.install("r", "1", "virtualbox", "amd64")
	e.install("r", "1", "virtualbox", "arm64")
	e.install("r", "1", "hyperv", "amd64")
	e.install("r", "2", "virtualbox", "")
	all := []string{"r hyperv 1 amd64", "r virtualbox 1 amd64", "r virtualbox 1 arm64", "r virtualbox 2 "}

	tests := []struct {
		req  box.RemoveRequest
		want []string
		err  error
	}{
		{req: box.RemoveRequest{AllVersions: true}, want: all},
		{req: box.RemoveRequest{}, err: box.ErrRemoveMultiVersion},
		{req: box.RemoveRequest{Version: "3"}, err: box.ErrRemoveVersionNotFound},
		{req: box.RemoveRequest{Version: "2"}, want: all[3:]},
		{req: box.RemoveRequest{Version: "1"}, err: box.ErrRemoveMultiProvider},
		{req: box.RemoveRequest{Version: "1", AllProviders: true}, want: all[:3]},
		{req: box.RemoveRequest{Version: "1", Provider: "docker"}, err: box.ErrRemoveProviderNotFound},
		{req: box.RemoveRequest{Version: "1", Provider: "hyperv"}, want: all[:1]},
		{req: box.RemoveRequest{Version: "1", Provider: "virtualbox"}, err: box.ErrRemoveMultiArchitecture},
		{req: box.RemoveRequest{Version: "1", Provider: "virtualbox", AllArchitectures: true}, want: all[1:3]},
		{req: box.RemoveRequest{Version: "1", Provider: "virtualbox", Architecture: "arm64"}, want: all[2:3]},
		{req: box.RemoveRequest{Version: "1", Provider: "virtualbox", Architecture: "mips"}, err: box.ErrRemoveArchitectureNotFound},
		{req: box.RemoveRequest{Version: "2", Architecture: box.ArchNone}, want: all[3:]},
		{req: box.RemoveRequest{AllVersions: true, Provider: "hyperv"}, err: box.ErrInvalidOptions},
		{req: box.RemoveRequest{AllVersions: true, Version: "1"}, err: box.ErrInvalidOptions},
		{req: box.RemoveRequest{AllProviders: true, Architecture: "amd64"}, err: box.ErrInvalidOptions},
	}
	for _, tt := range tests {
		tt.req.Name = "r"
		boxes, err := e.store.Select(tt.req)
		if !errors.Is(err, tt.err) || !slices.Equal(describe(boxes), tt.want) {
			t.Errorf("Select(%+v) = %q, %v; want %q, %v", tt.req, describe(boxes), err, tt.want, tt.err)
		}
	}

	boxes, err := e.store.Select(box.RemoveRequest{Name: "r", AllVersions: true})
	if err != nil {
		t.Fatal(err)
	}
	nameDir := filepath.Join(e.home, "boxes", "r")
	for i, b := range boxes {
		if err := e.store.Remove(context.Background(), b); err != nil {
			t.Fatal(err)
		}
		left, _, err := e.store.List()
		if err != nil || !slices.Equal(describe(left), all[i+1:]) {
			t.Fatalf("after removing %d: %q, %v", i+1, describe(left), err)
		}
	}
	if _, err := os.Stat(nameDir); err == nil {
		t.Error("the name directory is still there")
	}
	// Nothing but the boxes directory itself may remain.
	entries, err := os.ReadDir(filepath.Join(e.home, "boxes"))
	if err != nil || len(entries) != 0 {
		t.Errorf("store holds %v, %v", entries, err)
	}
}

func TestRemoveKeepsWhatItCannotRead(t *testing.T) {
	e := newEnv(t)
	b := e.install("k", "1", "virtualbox", "amd64")
	broken := filepath.Join(e.home, "boxes", "k", "2", "virtualbox", "disk")
	e.write("unused", nil)
	if err := os.MkdirAll(filepath.Dir(broken), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(broken, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.store.Remove(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	if readFile(t, broken) != "precious" {
		t.Error("an unreadable box was deleted")
	}
	for _, bad := range []box.Box{
		{Name: "..", Version: "1", Provider: "v"},
		{Name: "k", Version: "..", Provider: "v"},
		{Name: "k", Version: "1", Provider: ".."},
		{Name: "k", Version: "1", Provider: "v", Architecture: "../.."},
	} {
		if err := e.store.Remove(context.Background(), bad); !errors.Is(err, box.ErrInvalidName) {
			t.Errorf("Remove(%+v) = %v", bad, err)
		}
	}
}

func TestPrunable(t *testing.T) {
	e := newEnv(t)
	e.install("p", "1.0", "virtualbox", "amd64")
	e.install("p", "1.2", "virtualbox", "amd64")
	e.install("p", "1.1", "virtualbox", "arm64")
	e.install("p", "0.9", "hyperv", "amd64")
	e.install("q", "1", "virtualbox", "amd64")
	e.install("q", "2", "virtualbox", "amd64")

	keep, old, err := e.store.Prunable("", "")
	if err != nil || !slices.Equal(describe(old), []string{"p virtualbox 1.0 amd64", "q virtualbox 1 amd64"}) || len(keep) != 4 {
		t.Errorf("Prunable = keep %q, old %q, %v", describe(keep), describe(old), err)
	}
	keep, old, err = e.store.Prunable("q", "virtualbox")
	if err != nil || len(keep) != 1 || len(old) != 1 {
		t.Errorf("Prunable(q) = keep %q, old %q, %v", describe(keep), describe(old), err)
	}
}

func TestVerifyFindsChanges(t *testing.T) {
	e := newEnv(t)
	b := e.mustAdd(box.AddRequest{Name: "v", Sources: []string{e.boxFile("v.box", plainBox(file("d/disk", "data")))}})
	assertVerified(t, e.store, b)
	findings := func() []string {
		t.Helper()
		found, err := e.store.Verify(context.Background(), b)
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, f := range found {
			paths = append(paths, f.Path)
		}
		return paths
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(b.Dir, filepath.FromSlash(name)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("d/disk", "datA") // the same size
	write("extra", "x")
	if err := os.Remove(filepath.Join(b.Dir, "box.ovf")); err != nil {
		t.Fatal(err)
	}
	if got := findings(); !slices.Equal(got, []string{"box.ovf", "d/disk", "extra"}) {
		t.Errorf("findings = %q", got)
	}
	write("metadata.json", `{"provider":"hyperv"}`)
	if got := findings(); !slices.Contains(got, "metadata.json") {
		t.Errorf("findings = %q", got)
	}
	write("vgo-checksums.json", "{")
	if got := findings(); !slices.Contains(got, "vgo-checksums.json") {
		t.Errorf("findings = %q", got)
	}
	write("metadata.json", "{")
	if _, _, err := e.store.Find(box.Query{Name: "v"}); !errors.Is(err, box.ErrMetadataCorrupted) {
		t.Errorf("Find of a damaged box = %v", err)
	}
	// Forcing an add repairs it.
	e.mustAdd(box.AddRequest{Name: "v", Sources: []string{e.boxFile("v.box", plainBox())}, Force: true})
	assertVerified(t, e.store, b)
}

func TestRepackage(t *testing.T) {
	e := newEnv(t)
	b := e.mustAdd(box.AddRequest{Name: "o", Sources: []string{e.boxFile("o.box", plainBox(file("d/.hidden", "h")))}})
	e.write("package.box", []byte("older"))
	if err := e.store.Repackage(context.Background(), b, "package.box"); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(e.work, "package.box")
	again := e.mustAdd(box.AddRequest{Name: "again", Sources: []string{out}})
	if got, want := tree(t, again.Dir), tree(t, b.Dir); !slices.Equal(got, want) {
		t.Errorf("repackaged files %q, want %q", got, want)
	}
	assertVerified(t, e.store, again)

	inside := filepath.Join(b.Dir, "new.box")
	if err := e.store.Repackage(context.Background(), b, inside); !errors.Is(err, box.ErrInvalidOptions) {
		t.Errorf("Repackage into the store = %v", err)
	}

	before := readFile(t, out)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := e.store.Repackage(ctx, b, out); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped Repackage = %v", err)
	}
	if readFile(t, out) != before {
		t.Error("the old file was changed")
	}
	if got := tree(t, e.work); slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, ".tmp-") }) {
		t.Errorf("temporary files left: %v", got)
	}
}

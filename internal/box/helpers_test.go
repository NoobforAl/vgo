package box_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/download"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui"
)

// The download manager is what vgo fetches boxes with.
var _ box.Fetcher = (*download.Manager)(nil)

// httpFetcher is a small Fetcher over real HTTP, for test servers.
type httpFetcher struct {
	dir string

	mu       sync.Mutex
	requests []string
	removed  int
}

func (f *httpFetcher) read(ctx context.Context, req download.Request) ([]byte, http.Header, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req.URL)
	f.mu.Unlock()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	return body, resp.Header, err
}

func (f *httpFetcher) Get(ctx context.Context, req download.Request, limit int64) ([]byte, http.Header, string, error) {
	body, header, err := f.read(ctx, req)
	if err == nil && int64(len(body)) > limit {
		err = errors.New("over the limit")
	}
	return body, header, req.URL, err
}

func (f *httpFetcher) Fetch(ctx context.Context, req download.Request) (download.Result, error) {
	body, _, err := f.read(ctx, req)
	if err != nil {
		return download.Result{}, err
	}
	if req.Checksum.Value != "" && sum(body) != req.Checksum.Value {
		return download.Result{}, box.ErrChecksumMismatch.With("expected", req.Checksum.Value).With("actual", sum(body))
	}
	file, err := os.CreateTemp(f.dir, "fetched-*")
	if err != nil {
		return download.Result{}, err
	}
	_, err = file.Write(body)
	if err := errors.Join(err, file.Close()); err != nil {
		return download.Result{}, err
	}
	return download.Result{Path: file.Name(), Size: int64(len(body))}, nil
}

func (f *httpFetcher) Remove(res download.Result) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed++
	return os.Remove(res.Path)
}

func (f *httpFetcher) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

type env struct {
	t        *testing.T
	store    *box.Store
	home     string
	work     string
	vars     map[string]string
	free     uint64
	fetcher  *httpFetcher
	platform platform.Platform
}

func newEnv(t *testing.T) *env {
	t.Helper()
	base := t.TempDir()
	e := &env{
		t: t, home: filepath.Join(base, "home"), work: filepath.Join(base, "work"),
		free: 1 << 40, fetcher: &httpFetcher{dir: t.TempDir()},
	}
	if err := os.Mkdir(e.work, 0o700); err != nil {
		t.Fatal(err)
	}
	// Windows keeps the name of a deleted file while a virus scanner reads it,
	// which the cleanup of t.TempDir does not wait for.
	t.Cleanup(func() {
		for range 250 {
			if os.RemoveAll(base) == nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	e.vars = map[string]string{"VGO_HOME": e.home}
	e.platform = platform.Host()
	e.platform.Arch = "amd64"
	e.platform.LookupEnv = func(k string) (string, bool) { v, ok := e.vars[k]; return v, ok }
	e.platform.Getwd = func() (string, error) { return e.work, nil }
	e.platform.DiskFree = func(string) (uint64, error) { return e.free, nil }
	e.store = e.newStore(nil)
	return e
}

func (e *env) newStore(progress ui.Progress) *box.Store {
	e.t.Helper()
	home, err := state.NewHome(e.platform)
	if err != nil {
		e.t.Fatal(err)
	}
	return box.New(box.Options{Home: home, Platform: e.platform, Fetcher: e.fetcher, Progress: progress})
}

// member is one entry of a test archive.
type member struct {
	name, body, link string
	typ              byte // a tar type; zero is a regular file
}

func file(name, body string) member { return member{name: name, body: body} }

const virtualboxMetadata = `{"provider":"virtualbox"}`

func plainBox(extra ...member) []member {
	return append([]member{
		file("metadata.json", virtualboxMetadata),
		file("box.ovf", "<ovf/>"),
		file("Vagrantfile", "# box"),
	}, extra...)
}

func tarBytes(t *testing.T, members []member) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, m := range members {
		h := &tar.Header{Name: m.name, Typeflag: m.typ, Linkname: m.link, Mode: 0o644}
		if m.typ == 0 {
			h.Typeflag = tar.TypeReg
		}
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(m.body))
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(m.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipBytes(t *testing.T, members []member) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, m := range members {
		h := &zip.FileHeader{Name: m.name, Method: zip.Deflate}
		body := m.body
		switch m.typ {
		case tar.TypeSymlink:
			h.SetMode(fs.ModeSymlink | 0o777)
			body = m.link
		case tar.TypeChar:
			h.SetMode(fs.ModeDevice | fs.ModeCharDevice | 0o600)
		}
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// write puts a file into the working directory and returns its path.
func (e *env) write(name string, data []byte) string {
	e.t.Helper()
	path := filepath.Join(e.work, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		e.t.Fatal(err)
	}
	return path
}

func (e *env) boxFile(name string, members []member) string {
	e.t.Helper()
	return e.write(name, gzipBytes(e.t, tarBytes(e.t, members)))
}

func (e *env) add(req box.AddRequest) (box.Box, error) {
	e.t.Helper()
	return e.store.Add(context.Background(), req)
}

func (e *env) mustAdd(req box.AddRequest) box.Box {
	e.t.Helper()
	b, err := e.add(req)
	if err != nil {
		e.t.Fatalf("Add(%v): %v", req.Sources, err)
	}
	return b
}

// install adds a box of a version, provider and architecture through a local
// catalog. An architecture of "" is a catalog without architectures.
func (e *env) install(name, ver, provider, arch string) box.Box {
	e.t.Helper()
	key := strings.NewReplacer("/", "_", ":", "_").Replace(name) + "-" + ver + "-" + provider + "-" + arch
	path := e.boxFile(key+".box", []member{file("metadata.json", `{"provider":"`+provider+`"}`), file("disk", key)})
	entry := map[string]any{"name": provider, "url": path}
	if arch != "" {
		entry["architecture"] = arch
	}
	meta := e.write(key+".json", catalogJSON(e.t, name, ver, entry))
	return e.mustAdd(box.AddRequest{Sources: []string{meta}, Architecture: arch})
}

func catalogJSON(t *testing.T, name, ver string, providers ...map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"name":     name,
		"versions": []any{map[string]any{"version": ver, "providers": providers}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// serve returns a test server with fixed documents.
func serve(t *testing.T, files map[string][]byte) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(server.Close)
	return server
}

// tree lists the files of a directory, slash separated.
func tree(t *testing.T, dir string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		found = append(found, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(found)
	return found
}

// assertEmptyStore fails if anything at all is in the box store, or if a file
// appeared outside the home.
func (e *env) assertEmptyStore() {
	e.t.Helper()
	entries, err := os.ReadDir(filepath.Join(e.home, "boxes"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		e.t.Fatal(err)
	}
	for _, entry := range entries {
		e.t.Errorf("left in the store: %s", entry.Name())
	}
	top, err := os.ReadDir(filepath.Dir(e.home))
	if err != nil {
		e.t.Fatal(err)
	}
	for _, entry := range top {
		if entry.Name() != "home" && entry.Name() != "work" {
			e.t.Errorf("written outside the home: %s", entry.Name())
		}
	}
}

func assertVerified(t *testing.T, s *box.Store, b box.Box) {
	t.Helper()
	found, err := s.Verify(context.Background(), b)
	if err != nil || len(found) != 0 {
		t.Errorf("Verify: %v, %v", found, err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

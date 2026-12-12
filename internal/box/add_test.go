package box_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/download"
	"github.com/NoobforAl/vgo/internal/ui"
)

func TestAddBoxFile(t *testing.T) {
	e := newEnv(t)
	path := e.boxFile("x.box", plainBox(file("info.json", `{"Author":"me"}`)))
	for _, source := range []string{path, "file:///" + strings.TrimPrefix(filepath.ToSlash(path), "/"), "x.box", "./x.box"} {
		b := e.mustAdd(box.AddRequest{Name: "org/name", Sources: []string{source}, Force: true})
		want := filepath.Join(e.home, "boxes", "org-VAGRANTSLASH-name", "0", "amd64", "virtualbox")
		if b.Dir != want || b.Name != "org/name" || b.Version != "0" || b.Provider != "virtualbox" || b.Architecture != "amd64" {
			t.Fatalf("Add(%s) = %+v", source, b)
		}
		assertVerified(t, e.store, b)
		info, err := b.Info()
		if err != nil || info["Author"] != "me" {
			t.Errorf("Info = %v, %v", info, err)
		}
	}
	boxes, warnings, err := e.store.List()
	if err != nil || len(warnings) != 0 || len(boxes) != 1 || boxes[0].Name != "org/name" {
		t.Errorf("List = %+v, %v, %v", boxes, warnings, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the source file is gone: %v", err)
	}
}

func TestAddArchitectureOfABoxFile(t *testing.T) {
	tests := []struct {
		request, inBox, want string
	}{
		{"", "", "amd64"},
		{box.ArchAuto, "arm64", "arm64"},
		{box.ArchAuto, "unknown", "amd64"},
		{"i386", "arm64", "i386"},
		{box.ArchNone, "arm64", ""},
	}
	for _, tt := range tests {
		e := newEnv(t)
		meta := `{"provider":"virtualbox","architecture":"` + tt.inBox + `"}`
		path := e.boxFile("x.box", []member{file("metadata.json", meta)})
		b := e.mustAdd(box.AddRequest{Name: "a", Sources: []string{path}, Architecture: tt.request})
		if b.Architecture != tt.want {
			t.Errorf("request %q, box %q: stored as %q, want %q", tt.request, tt.inBox, b.Architecture, tt.want)
		}
	}
}

func TestAddRefusesBadRequests(t *testing.T) {
	e := newEnv(t)
	path := e.boxFile("x.box", plainBox())
	catalog := e.write("c.json", catalogJSON(t, "c", "1", map[string]any{"name": "virtualbox", "url": path}))
	good := download.Checksum{Type: "sha256", Value: strings.Repeat("0", 64)}
	tests := []struct {
		name string
		req  box.AddRequest
		want error
	}{
		{"no source", box.AddRequest{Name: "n"}, box.ErrInvalidOptions},
		{"no name", box.AddRequest{Sources: []string{path}}, box.ErrAddNameRequired},
		{"version of a file", box.AddRequest{Name: "n", Sources: []string{path}, Version: "1"}, box.ErrAddDirectVersion},
		{"bad version", box.AddRequest{Name: "n", Sources: []string{path}, Version: "x y"}, box.ErrVersionInvalid},
		{"bad name", box.AddRequest{Name: `a\b`, Sources: []string{path}}, box.ErrInvalidName},
		{"name leaving the store", box.AddRequest{Name: "..", Sources: []string{path}}, box.ErrInvalidName},
		{"bad provider", box.AddRequest{Name: "n", Sources: []string{path}, Providers: []string{"../x"}}, box.ErrInvalidName},
		{"bad architecture", box.AddRequest{Name: "n", Sources: []string{path}, Architecture: "../x"}, box.ErrInvalidName},
		{"other provider", box.AddRequest{Name: "n", Sources: []string{path}, Providers: []string{"hyperv"}}, box.ErrProviderDoesntMatch},
		{"checksum type", box.AddRequest{Name: "n", Sources: []string{path}, Checksum: download.Checksum{Type: "crc", Value: "1"}}, box.ErrChecksumInvalidType},
		{"checksum without type", box.AddRequest{Name: "n", Sources: []string{path}, Checksum: download.Checksum{Value: good.Value}}, box.ErrChecksumInvalidType},
		{"short checksum", box.AddRequest{Name: "n", Sources: []string{path}, Checksum: download.Checksum{Type: "sha256", Value: "ab"}}, box.ErrChecksumInvalid},
		{"checksum of a catalog", box.AddRequest{Sources: []string{catalog}, Checksum: good}, box.ErrInvalidOptions},
		{"catalog with another name", box.AddRequest{Name: "other", Sources: []string{catalog}}, box.ErrAddNameMismatch},
		{"catalog among mirrors", box.AddRequest{Name: "c", Sources: []string{catalog, path}}, box.ErrAddMetadataMultiURL},
		{"missing file", box.AddRequest{Name: "n", Sources: []string{"nothing.box"}}, box.ErrFileNotExist},
		{"missing relative file", box.AddRequest{Name: "n", Sources: []string{"./a/nothing.box"}}, box.ErrFileNotExist},
		{"other scheme", box.AddRequest{Name: "n", Sources: []string{"ftp://example.invalid/x.box"}}, box.ErrUnsupportedSource},
		{"file on another computer", box.AddRequest{Name: "n", Sources: []string{"file://host/x.box"}}, box.ErrUnsupportedSource},
		{"no server", box.AddRequest{Sources: []string{"org/name"}}, box.ErrServerNotSet},
		{"bad server", box.AddRequest{Sources: []string{"org/name"}, ServerURL: "ftp://x"}, box.ErrServerURL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := e.add(tt.req); !errors.Is(err, tt.want) {
				t.Errorf("Add = %v, want %v", err, tt.want)
			}
		})
	}
	e.assertEmptyStore()
}

func TestAddChecksum(t *testing.T) {
	e := newEnv(t)
	path := e.boxFile("x.box", plainBox())
	data := []byte(readFile(t, path))
	server := serve(t, map[string][]byte{"/x.box": data})
	wrong := download.Checksum{Type: "sha256", Value: strings.Repeat("a", 64)}
	for _, source := range []string{path, server.URL + "/x.box"} {
		_, err := e.add(box.AddRequest{Name: "c", Sources: []string{source}, Checksum: wrong})
		if !errors.Is(err, box.ErrChecksumMismatch) {
			t.Errorf("Add(%s) = %v", source, err)
		}
		e.assertEmptyStore()
	}
	right := download.Checksum{Type: "SHA256", Value: strings.ToUpper(sum(data))}
	e.mustAdd(box.AddRequest{Name: "c", Sources: []string{path}, Checksum: right})

	if err := box.VerifyFile(context.Background(), path, "sha256:"+sum(data)); err != nil {
		t.Errorf("VerifyFile: %v", err)
	}
	err := box.VerifyFile(context.Background(), path, "md5:"+strings.Repeat("0", 32))
	if !errors.Is(err, box.ErrChecksumMismatch) {
		t.Errorf("VerifyFile = %v", err)
	}
	if err := box.VerifyFile(context.Background(), path, "sha256"); !errors.Is(err, box.ErrInvalidOptions) {
		t.Errorf("VerifyFile = %v", err)
	}
}

func TestAddFromURL(t *testing.T) {
	e := newEnv(t)
	data := []byte(readFile(t, e.boxFile("x.box", plainBox())))
	server := serve(t, map[string][]byte{"/x.box": data})

	// Without a name the address must be a catalog.
	_, err := e.add(box.AddRequest{Sources: []string{server.URL + "/x.box"}})
	if !errors.Is(err, box.ErrAddNameRequired) {
		t.Fatalf("Add without a name = %v", err)
	}
	_, err = e.add(box.AddRequest{Name: "u", Version: "1", Sources: []string{server.URL + "/x.box"}})
	if !errors.Is(err, box.ErrAddDirectVersion) {
		t.Fatalf("Add with a version = %v", err)
	}
	b := e.mustAdd(box.AddRequest{Name: "u", Sources: []string{server.URL + "/x.box"}})
	if b.MetadataURL != "" || e.fetcher.removed != 1 {
		t.Errorf("box %+v, removed %d downloads", b, e.fetcher.removed)
	}
	if left := tree(t, e.fetcher.dir); len(left) != 0 {
		t.Errorf("downloads left: %v", left)
	}

	// The next mirror is tried when one fails.
	var messages []string
	e.mustAdd(box.AddRequest{
		Name: "m", Sources: []string{server.URL + "/gone.box", "nothing.box", server.URL + "/x.box"},
		Report: func(m string) { messages = append(messages, m) },
	})
	if n := strings.Count(strings.Join(messages, "\n"), "Error downloading"); n != 2 {
		t.Errorf("messages %q", messages)
	}
}

func TestAddNeverShowsCredentials(t *testing.T) {
	e := newEnv(t)
	server := serve(t, nil)
	address := strings.Replace(server.URL, "http://", "http://me:sesame@", 1) + "/x.box"
	var messages []string
	report := func(m string) { messages = append(messages, m) }
	for _, req := range []box.AddRequest{
		{Name: "s", Sources: []string{address}, Report: report},
		{Sources: []string{address}, Report: report},
		{Sources: []string{"org/name"}, ServerURL: address, Report: report},
		{Name: "s", Sources: []string{"ftp://me:sesame@example.invalid/x"}},
	} {
		_, err := e.add(req)
		if err == nil {
			t.Fatal("Add succeeded")
		}
		messages = append(messages, err.Error())
	}
	if all := strings.Join(messages, "\n"); strings.Contains(all, "sesame") {
		t.Errorf("a password is shown:\n%s", all)
	}
}

func TestAddExisting(t *testing.T) {
	e := newEnv(t)
	first := e.boxFile("a.box", plainBox(file("mark", "first")))
	second := e.boxFile("b.box", plainBox(file("mark", "second")))
	e.mustAdd(box.AddRequest{Name: "b", Sources: []string{first}})
	for _, providers := range [][]string{nil, {"virtualbox"}} {
		_, err := e.add(box.AddRequest{Name: "b", Sources: []string{second}, Providers: providers})
		if !errors.Is(err, box.ErrAlreadyExists) {
			t.Fatalf("Add again = %v", err)
		}
	}
	b := e.mustAdd(box.AddRequest{Name: "b", Sources: []string{second}, Force: true})
	if got := readFile(t, filepath.Join(b.Dir, "mark")); got != "second" {
		t.Errorf("mark = %q", got)
	}
	assertVerified(t, e.store, b)

	// The default architecture also means a box stored without one: it is in the
	// way, and --force replaces it.
	flat := e.mustAdd(box.AddRequest{Name: "f", Sources: []string{first}, Architecture: box.ArchNone})
	_, err := e.add(box.AddRequest{Name: "f", Sources: []string{second}})
	if !errors.Is(err, box.ErrAlreadyExists) {
		t.Fatalf("Add over a flat box = %v", err)
	}
	e.mustAdd(box.AddRequest{Name: "f", Sources: []string{second}, Force: true})
	if _, err := os.Stat(flat.Dir); err == nil {
		t.Error("the flat box is still there")
	}

	// A failed forced add keeps the box that was there.
	bad := e.write("bad.box", []byte("garbage"))
	if _, err := e.add(box.AddRequest{Name: "b", Sources: []string{bad}, Force: true}); err == nil {
		t.Fatal("garbage was added")
	}
	assertVerified(t, e.store, b)
}

// cancelling stops the run as soon as unpacking writes something.
type cancelling struct{ cancel context.CancelFunc }

func (c cancelling) Start(string, int64, ui.Unit) ui.Task { return c }
func (c cancelling) Add(int64)                            { c.cancel() }
func (c cancelling) Set(int64)                            {}
func (c cancelling) Describe(string)                      {}
func (c cancelling) Finish(error)                         {}

func TestInterruptedAdd(t *testing.T) {
	e := newEnv(t)
	path := e.boxFile("x.box", plainBox(file("z-disk", strings.Repeat("d", 1<<20))))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := e.newStore(cancelling{cancel}).Add(ctx, box.AddRequest{Name: "i", Sources: []string{path}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Add = %v", err)
	}
	e.assertEmptyStore()

	server := serve(t, map[string][]byte{"/x.box": []byte(readFile(t, path))})
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	_, err = e.newStore(cancelling{cancel}).Add(ctx, box.AddRequest{Name: "i", Sources: []string{server.URL + "/x.box"}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Add = %v", err)
	}
	if e.fetcher.removed != 0 {
		t.Error("the download of a stopped run was deleted")
	}

	// What a killed run left behind is removed by the next add.
	left := filepath.Join(e.home, "boxes", ".tmp-0123456789abcdef-1")
	if err := os.MkdirAll(filepath.Join(left, "virtualbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	if boxes, _, err := e.store.List(); err != nil || len(boxes) != 0 {
		t.Errorf("List = %v, %v", boxes, err)
	}
	e.mustAdd(box.AddRequest{Name: "i", Sources: []string{path}})
	if _, err := os.Stat(left); err == nil {
		t.Error("the leftover is still there")
	}
}

func TestConcurrentAdds(t *testing.T) {
	for _, force := range []bool{false, true} {
		e := newEnv(t)
		path := e.boxFile("x.box", plainBox(file("disk", strings.Repeat("d", 1<<18))))
		server := serve(t, map[string][]byte{"/x.box": []byte(readFile(t, path))})
		var (
			wg   sync.WaitGroup
			errs [4]error
		)
		for i := range errs {
			store := e.newStore(nil)
			source := path
			if i%2 == 1 {
				source = server.URL + "/x.box"
			}
			wg.Go(func() {
				_, errs[i] = store.Add(context.Background(), box.AddRequest{Name: "c", Sources: []string{source}, Force: force})
			})
		}
		wg.Wait()
		added := 0
		for _, err := range errs {
			switch {
			case err == nil:
				added++
			case force || !errors.Is(err, box.ErrAlreadyExists):
				t.Errorf("force %v: Add = %v", force, err)
			}
		}
		if want := map[bool]int{false: 1, true: 4}[force]; added != want {
			t.Errorf("force %v: %d adds succeeded, want %d", force, added, want)
		}
		boxes, _, err := e.store.List()
		if err != nil || len(boxes) != 1 {
			t.Fatalf("List = %v, %v", boxes, err)
		}
		assertVerified(t, e.store, boxes[0])
		entries, err := os.ReadDir(filepath.Join(e.home, "boxes"))
		if err != nil || len(entries) != 1 {
			t.Errorf("store holds %v, %v", entries, err)
		}
	}
}

func TestDiskSpace(t *testing.T) {
	e := newEnv(t)
	disk := strings.Repeat("d", 5000)
	path := e.boxFile("x.box", []member{file("metadata.json", virtualboxMetadata), file("disk", disk)})
	need := uint64(len(virtualboxMetadata) + len(disk))
	e.free = need - 1
	var asked []box.Shortage
	answer := false
	confirm := func(_ context.Context, s box.Shortage) (bool, error) {
		asked = append(asked, s)
		return answer, nil
	}
	req := box.AddRequest{Name: "d", Sources: []string{path}}
	if _, err := e.add(req); !errors.Is(err, box.ErrDiskSpace) {
		t.Fatalf("Add without a way to ask = %v", err)
	}
	req.Confirm = confirm
	if _, err := e.add(req); !errors.Is(err, box.ErrDiskSpace) {
		t.Fatalf("Add refused = %v", err)
	}
	e.assertEmptyStore()
	answer = true
	e.mustAdd(req)
	if len(asked) != 2 || asked[1].Need != need || asked[1].Free != need-1 {
		t.Errorf("asked %+v", asked)
	}

	// A catalog that gives the size is checked before the download.
	server := serve(t, nil)
	meta := e.write("c.json", catalogJSON(t, "s", "1", map[string]any{
		"name": "virtualbox", "url": server.URL + "/x.box", "size": 1000,
	}))
	e.free = 1999
	before := e.fetcher.count()
	_, err := e.add(box.AddRequest{Sources: []string{meta}})
	if !errors.Is(err, box.ErrDiskSpace) || e.fetcher.count() != before {
		t.Errorf("Add = %v after %d requests", err, e.fetcher.count()-before)
	}
}

func TestAddShortName(t *testing.T) {
	e := newEnv(t)
	data := []byte(readFile(t, e.boxFile("x.box", plainBox())))
	files := map[string][]byte{"/x.box": data}
	server := serve(t, files)
	entry := map[string]any{"name": "virtualbox", "url": server.URL + "/x.box", "checksum": sum(data), "checksum_type": "sha256"}
	files["/api/v2/vagrant/org/api"] = catalogJSON(t, "org/api", "1.0", entry)
	files["/org/plain"] = catalogJSON(t, "org/plain", "2.0", entry)
	files["/org/html"] = []byte("<html></html>")

	e.vars["VAGRANT_SERVER_URL"] = server.URL + "/"
	// The variable wins over the configuration.
	b := e.mustAdd(box.AddRequest{Sources: []string{"org/api"}, ServerURL: "http://unused.invalid"})
	if b.Version != "1.0" || b.MetadataURL != server.URL+"/api/v2/vagrant/org/api" {
		t.Errorf("Add = %+v", b)
	}
	delete(e.vars, "VAGRANT_SERVER_URL")
	b = e.mustAdd(box.AddRequest{Sources: []string{"org/plain"}, ServerURL: server.URL})
	if b.Version != "2.0" || b.MetadataURL != server.URL+"/org/plain" {
		t.Errorf("Add = %+v", b)
	}
	for _, name := range []string{"org/none", "org/html"} {
		_, err := e.add(box.AddRequest{Sources: []string{name}, ServerURL: server.URL})
		if !errors.Is(err, box.ErrAddShortNotFound) {
			t.Errorf("Add(%s) = %v", name, err)
		}
	}
	boxes, _, err := e.store.List()
	if err != nil || len(boxes) != 2 || !slices.ContainsFunc(boxes, func(b box.Box) bool { return b.MetadataURL != "" }) {
		t.Errorf("List = %+v, %v", boxes, err)
	}
}

func TestRemoteCatalogCannotNameLocalFiles(t *testing.T) {
	e := newEnv(t)
	path := e.boxFile("x.box", plainBox())
	for _, url := range []string{path, "file:///" + strings.TrimPrefix(filepath.ToSlash(path), "/"), "x.box", "boxes/x.box"} {
		server := serve(t, map[string][]byte{"/c.json": catalogJSON(t, "r", "1", map[string]any{"name": "virtualbox", "url": url})})
		_, err := e.add(box.AddRequest{Sources: []string{server.URL + "/c.json"}})
		if !errors.Is(err, box.ErrUnsupportedSource) {
			t.Errorf("Add with url %q = %v", url, err)
		}
	}
	e.assertEmptyStore()
}

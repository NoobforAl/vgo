package box

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	store "github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/ui"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

type fixture struct {
	t    *testing.T
	root string
	env  map[string]string
	free uint64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	return &fixture{t: t, root: root, free: 1 << 40, env: map[string]string{"VGO_HOME": filepath.Join(root, "home")}}
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) run(answers []string, args ...string) (string, error) {
	rec := &uitest.Recorder{Answers: answers}
	code, err := Command().Run(context.Background(), &cli.Invocation{
		Args: args, UI: rec, Scrubber: &secrets.Scrubber{}, Progress: ui.Discard,
		Platform: platform.Platform{
			OS:          "linux",
			Arch:        "amd64",
			LookupEnv:   func(k string) (string, bool) { v, ok := f.env[k]; return v, ok },
			UserHomeDir: func() (string, error) { return f.root, nil },
			Getwd:       func() (string, error) { return f.root, nil },
			DiskFree:    func(string) (uint64, error) { return f.free, nil },
		},
	})
	if (err == nil) != (code == 0) {
		f.t.Errorf("%v: exit %d with error %v", args, code, err)
	}
	return rec.Text(), err
}

func (f *fixture) ok(args ...string) string {
	f.t.Helper()
	out, err := f.run(nil, args...)
	if err != nil {
		f.t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

func boxBytes(t *testing.T, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zip := gzip.NewWriter(&buf)
	archive := tar.NewWriter(zip)
	// In a fixed order, so that equal content gives equal bytes and checksums.
	for _, file := range [][2]string{{"metadata.json", `{"provider":"virtualbox"}`}, {"disk.vmdk", content}} {
		name, data := file[0], file[1]
		if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zip.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func (f *fixture) boxFile(name, content string) string {
	f.t.Helper()
	path := filepath.Join(f.root, name)
	f.must(os.WriteFile(path, boxBytes(f.t, content), 0o600))
	return path
}

// catalog serves a box "org/name" with the given versions.
func catalog(t *testing.T, versions *[]string) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if version, ok := strings.CutPrefix(r.URL.Path, "/files/"); ok {
			_, _ = w.Write(boxBytes(t, version))
			return
		}
		var list []string
		for _, v := range *versions {
			sum := sha256.Sum256(boxBytes(t, v))
			list = append(list, fmt.Sprintf(`{"version":%q,"providers":[{"name":"virtualbox","url":%q,"checksum_type":"sha256","checksum":%q}]}`,
				v, server.URL+"/files/"+v, hex.EncodeToString(sum[:])))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"name":"org/name","versions":[%s]}`, strings.Join(list, ","))
	}))
	t.Cleanup(server.Close)
	return server
}

func expect(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(out, part) {
			t.Errorf("output does not contain %q:\n%s", part, out)
		}
	}
}

func TestLocalBoxLifecycle(t *testing.T) {
	f := newFixture(t)
	expect(t, f.ok("list"), "no installed boxes")
	file := f.boxFile("a.box", "one")

	expect(t, f.ok("add", "--name", "local/a", file), "Successfully added box 'local/a' (v0)")
	if _, err := f.run(nil, "add", "local/a", file); !errors.Is(err, store.ErrAlreadyExists) {
		t.Errorf("second add: %v", err)
	}
	f.ok("add", "local/a", file, "--force")
	expect(t, f.ok("list"), "local/a (virtualbox, 0, (amd64))")

	f.ok("repackage", "local/a", "virtualbox", "0")
	if _, err := os.Stat(filepath.Join(f.root, "package.box")); err != nil {
		t.Error(err)
	}
	if _, err := f.run(nil, "repackage", "local/a", "virtualbox", "9"); !errors.Is(err, store.ErrNotFoundWithProviderAndVersion) {
		t.Errorf("repackage of a missing version: %v", err)
	}
	expect(t, f.ok("remove", "local/a"), "Removing box 'local/a'")
	expect(t, f.ok("list"), "no installed boxes")
}

func TestCatalogOutdatedUpdateAndPrune(t *testing.T) {
	f := newFixture(t)
	versions := []string{"1.0"}
	server := catalog(t, &versions)
	f.env["VAGRANT_SERVER_URL"] = server.URL

	expect(t, f.ok("add", "org/name"), "(v1.0)")
	expect(t, f.ok("outdated", "--global"), "up to date (v1.0)")
	expect(t, f.ok("update", "--box", "org/name"), "running the latest version")

	versions = append(versions, "2.0")
	expect(t, f.ok("outdated", "--global"), "Current: 1.0. Latest: 2.0")
	expect(t, f.ok("update", "--box", "org/name"), "Successfully added box 'org/name' (v2.0)")
	expect(t, f.ok("list"), "org/name (virtualbox, 1.0)", "org/name (virtualbox, 2.0)")

	expect(t, f.ok("prune", "--dry-run"), "Would remove 'org/name' (v1.0)")
	expect(t, f.ok("list"), "1.0")
	f.ok("prune")
	if out := f.ok("list"); strings.Contains(out, "1.0") {
		t.Errorf("prune kept the old version:\n%s", out)
	}
	expect(t, f.ok("prune"), "No old versions")
}

func TestProjectMachines(t *testing.T) {
	f := newFixture(t)
	versions := []string{"1.0"}
	f.env["VAGRANT_SERVER_URL"] = catalog(t, &versions).URL
	f.ok("add", "org/name")
	versions = append(versions, "2.0")
	f.must(os.WriteFile(filepath.Join(f.root, "Vagrantfile"), []byte(`Vagrant.configure("2") do |c|
  c.vm.define "web" do |w|
    w.vm.box = "org/name"
    w.vm.box_version = "< 2.0"
  end
  c.vm.define "db" do |d|
    d.vm.box = "org/missing"
  end
end
`), 0o600))

	expect(t, f.ok("outdated"), "up to date (v1.0)", "'org/missing' is not installed")
	expect(t, f.ok("update", "web"), "running the latest version")
	if _, err := f.run(nil, "update", "nope"); !errors.Is(err, errMachine) {
		t.Errorf("unknown machine: %v", err)
	}
}

func TestShortDiskAsksAndCancelsByDefault(t *testing.T) {
	f := newFixture(t)
	file := f.boxFile("a.box", "one")
	f.free = 1

	out, err := f.run([]string{""}, "add", "local/a", file)
	if !errors.Is(err, store.ErrDiskSpace) {
		t.Errorf("an empty answer must cancel: %v", err)
	}
	expect(t, out, "not enough free disk space")
	expect(t, f.ok("list"), "no installed boxes")

	if out, err := f.run([]string{"y"}, "add", "local/a", file); err != nil {
		t.Fatal(err, out)
	}
	f.ok("remove", "local/a")
	expect(t, f.ok("add", "local/a", file, "--ignore-disk-space"), "--ignore-disk-space")
}

func TestBadInput(t *testing.T) {
	f := newFixture(t)
	file := f.boxFile("a.box", "one")
	for _, args := range [][]string{
		{"nonsense"}, {"add"}, {"add", "a", "b", "c"}, {"add", "--name", "x", "y", file},
		{"add", "a", file, "--checksum", "abc"}, {"add", "a", file, "--checksum-type", "sha256"},
		{"list", "x"}, {"remove"}, {"repackage", "a"}, {"update", "--architecture", "amd64"},
		{"update", "--box", "a", "web"}, {"outdated", "--global", "web"},
	} {
		if _, err := f.run(nil, args...); !errors.Is(err, cli.ErrInvalidOptions) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if _, err := f.run(nil, "add", "a", file, "--checksum", "sha256:"+strings.Repeat("0", 64)); !errors.Is(err, store.ErrChecksumMismatch) {
		t.Errorf("checksum mismatch: %v", err)
	}
	if _, err := f.run(nil, "update", "--box", "absent"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("update of a missing box: %v", err)
	}
	expect(t, f.ok("list"), "no installed boxes")
	expect(t, f.ok(), "Available subcommands")
	expect(t, f.ok("add", "-h"), "--box-version")
}

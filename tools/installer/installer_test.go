package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMSIVersion(t *testing.T) {
	for _, c := range []struct {
		in, want string
		full     bool
	}{
		{"1.2.3", "1.2.3", true},
		{"0.0.1-snapshot+584d930", "0.0.1", false},
		{"1.0.0-rc.1", "1.0.0", false},
		{"255.255.65535", "255.255.65535", true},
	} {
		got, full, err := msiVersion(c.in)
		if err != nil || got != c.want || full != c.full {
			t.Errorf("msiVersion(%q) = %q, %v, %v; want %q, %v", c.in, got, full, err, c.want, c.full)
		}
	}
	for _, in := range []string{"", "1.2", "v1.2.3", "1.2.3.4", "256.0.0", "0.256.0", "0.0.65536", "99999999999.0.0", "1.2.3 "} {
		if got, _, err := msiVersion(in); err == nil {
			t.Errorf("msiVersion(%q) = %q, want an error", in, got)
		}
	}
}

func TestAddChecksums(t *testing.T) {
	dir := t.TempDir()
	sums := filepath.Join(dir, "checksums.txt")
	msi := filepath.Join(dir, "vgo.msi")
	write(t, sums, "aaaa  vgo.zip\nbbbb  old.msi\n")
	write(t, msi, "one")
	for range 2 { // running it again adds no second line
		if err := addChecksums(sums, []string{msi}); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(sums)
	if err != nil {
		t.Fatal(err)
	}
	const sum = "7692c3ad3540bb803c020b3aee66cd8887123234ea0c6e7143c0add73ff431ed"
	if want := "aaaa  vgo.zip\n" + sum + "  vgo.msi\n"; string(b) != want {
		t.Errorf("checksums.txt is %q, want %q", b, want)
	}
	if err := checkChecksum(sums, msi); err != nil {
		t.Error(err)
	}
	write(t, msi, "two")
	if err := checkChecksum(sums, msi); err == nil {
		t.Error("a changed file passed")
	}
	if err := checkChecksum(sums, sums); err == nil {
		t.Error("a file without a line passed")
	}
}

func TestReadRelease(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "metadata.json"), `{"version":"1.2.3-rc.1"}`)
	write(t, filepath.Join(dir, "artifacts.json"), `[
		{"name":"vgo_1_windows_amd64.zip","goos":"windows","goarch":"amd64","type":"Archive"},
		{"name":"vgo.exe","goos":"windows","goarch":"amd64","type":"Binary"},
		{"name":"vgo_1_linux_amd64.tar.gz","goos":"linux","goarch":"amd64","type":"Archive"}]`)
	rel, err := readRelease(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rel.msi != "1.2.3" || rel.full || len(rel.pkgs) != 1 ||
		rel.pkgs[0].msi != filepath.Join(dir, "vgo_1_windows_amd64.msi") {
		t.Errorf("release is %+v", rel)
	}
}

func TestWingetRefusesWhatIsNotTrue(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/vgo.msi" {
			_, _ = w.Write([]byte("other contents"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	dir := t.TempDir()
	msi := filepath.Join(dir, "vgo.msi")
	write(t, msi, "contents")
	write(t, filepath.Join(dir, "checksums.txt"), "")
	if err := addChecksums(filepath.Join(dir, "checksums.txt"), []string{msi}); err != nil {
		t.Fatal(err)
	}
	rel := release{dist: dir, version: "1.2.3", msi: "1.2.3", full: true, pkgs: []pkg{{arch: "amd64", msi: msi}}}
	snapshot := rel
	snapshot.full = false

	for _, c := range []struct {
		name, url, want string
		rel             release
	}{
		{"snapshot", srv.URL + "/v1", "not a release", snapshot},
		{"no address", "", "https://", rel},
		{"plain http", "http://example.com/v1", "https://", rel},
		{"not published", srv.URL + "/v2", "404", rel},
		{"other file published", srv.URL + "/v1", "is not the file in dist", rel},
	} {
		out := filepath.Join(dir, "winget")
		err := writeWinget(t.Context(), srv.Client(), c.rel, c.url, out)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error is %v, want one with %q", c.name, err, c.want)
		}
		if _, err := os.Stat(out); err == nil {
			t.Errorf("%s: files were written", c.name)
		}
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

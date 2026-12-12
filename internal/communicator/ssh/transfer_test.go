package ssh

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func newRawKey(t *testing.T) *ed25519.PrivateKey {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &private
}

func writeFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

func wantFile(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
		return
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s holds %d bytes that are not the %d wanted", path, len(got), len(want))
	}
}

func TestUploadAndDownload(t *testing.T) {
	s, _, c := connected(t, nil)
	host := t.TempDir()
	// Every byte value, and more than a channel window.
	content := make([]byte, 5<<20)
	if _, err := rand.Read(content); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(host, "data.bin")
	writeFile(t, source, content)
	// The guest's paths are those of the server's shell.
	guest := filepath.ToSlash(s.home)

	odd := guest + "/a dir/it's $HOME;x"
	for to, landed := range map[string]string{
		odd:                  "a dir/it's $HOME;x", // quoted, and the parent is made
		guest + "/into/":     "into/data.bin",
		guest + "/.ssh":      ".ssh/data.bin", // an existing directory
		"~/tilde/copy":       "tilde/copy",
		guest + "/again.bin": "again.bin",
	} {
		if err := c.Upload(limited(t), source, to); err != nil {
			t.Fatalf("Upload to %s: %v", to, err)
		}
		wantFile(t, filepath.Join(s.home, landed), content)
	}

	downloaded := filepath.Join(host, "back.bin")
	writeFile(t, downloaded, []byte("old"))
	if err := c.Download(limited(t), odd, downloaded); err != nil {
		t.Fatal(err)
	}
	wantFile(t, downloaded, content)
	// Into a directory, under its own name.
	if err := c.Download(limited(t), "~/again.bin", host); err != nil {
		t.Fatal(err)
	}
	wantFile(t, filepath.Join(host, "again.bin"), content)

	// An empty file.
	empty := filepath.Join(host, "empty")
	writeFile(t, empty, nil)
	if err := c.Upload(limited(t), empty, guest+"/empty"); err != nil {
		t.Fatal(err)
	}
	if err := c.Download(limited(t), guest+"/empty", filepath.Join(host, "empty.back")); err != nil {
		t.Fatal(err)
	}
	wantFile(t, filepath.Join(host, "empty.back"), []byte{})
}

func TestUploadDirectory(t *testing.T) {
	s, _, c := connected(t, nil)
	host := filepath.Join(t.TempDir(), "tree")
	writeFile(t, filepath.Join(host, "top"), []byte("1"))
	writeFile(t, filepath.Join(host, "sub", "deeper", "leaf"), []byte("2"))
	if err := os.MkdirAll(filepath.Join(host, "hollow"), 0o755); err != nil {
		t.Fatal(err)
	}
	guest := filepath.ToSlash(s.home)

	for from, root := range map[string]string{
		host:        "whole/tree", // under its own name
		host + "/.": "contents",   // only what is in it
	} {
		to := guest + "/contents"
		if root == "whole/tree" {
			to = guest + "/whole"
		}
		if err := c.Upload(limited(t), from, to); err != nil {
			t.Fatalf("Upload(%s): %v", from, err)
		}
		wantFile(t, filepath.Join(s.home, root, "top"), []byte("1"))
		wantFile(t, filepath.Join(s.home, root, "sub", "deeper", "leaf"), []byte("2"))
		if info, err := os.Stat(filepath.Join(s.home, root, "hollow")); err != nil || !info.IsDir() {
			t.Errorf("the empty directory: %v", err)
		}
	}
}

func TestTransferFailures(t *testing.T) {
	s, _, c := connected(t, nil)
	host := t.TempDir()
	guest := filepath.ToSlash(s.home)
	source := filepath.Join(host, "f")
	writeFile(t, source, []byte("x"))

	if err := c.Upload(limited(t), filepath.Join(host, "none"), guest+"/x"); !errors.Is(err, ErrTransfer) {
		t.Errorf("nothing to upload: %v", err)
	}
	// A file where a directory is needed.
	writeFile(t, filepath.Join(s.home, "plain"), []byte("x"))
	if err := c.Upload(limited(t), source, guest+"/plain/f"); !errors.Is(err, ErrTransfer) {
		t.Errorf("into a file: %v", err)
	}
	if err := c.Upload(limited(t), host, guest+"/plain"); !errors.Is(err, ErrTransfer) {
		t.Errorf("a directory into a file: %v", err)
	}

	target := filepath.Join(host, "kept")
	writeFile(t, target, []byte("kept"))
	for _, from := range []string{guest + "/none", guest} {
		if err := c.Download(limited(t), from, target); !errors.Is(err, ErrTransfer) {
			t.Errorf("Download(%s): %v", from, err)
		}
	}
	wantFile(t, target, []byte("kept"))
	if err := c.Download(limited(t), guest+"/plain", filepath.Join(host, "no", "such")); !errors.Is(err, ErrTransfer) {
		t.Errorf("into a missing directory: %v", err)
	}
	entries, err := os.ReadDir(host)
	if err != nil || len(entries) != 2 {
		t.Errorf("temporary files are left: %v %v", entries, err)
	}

	if err := transferError("a", "b", "cat: b: Permission denied"); !errors.Is(err, ErrPermissionDenied) {
		t.Errorf("permission: %v", err)
	}
}

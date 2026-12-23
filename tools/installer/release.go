package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// release is what GoReleaser left in dist/.
type release struct {
	dist    string
	version string // as "vgo version" prints it
	msi     string // x.y.z
	full    bool   // version is x.y.z itself, not a snapshot
	pkgs    []pkg
}

// pkg is one Windows archive and the installer made from it.
type pkg struct {
	arch string // GOARCH
	zip  string // path
	msi  string // path
}

func (r release) checksums() string { return filepath.Join(r.dist, "checksums.txt") }

func readRelease(dist string) (release, error) {
	rel := release{dist: dist}
	var meta struct {
		Version string `json:"version"`
	}
	if err := readJSON(filepath.Join(dist, "metadata.json"), &meta); err != nil {
		return rel, fmt.Errorf("%w (run make release-snapshot first)", err)
	}
	rel.version = meta.Version
	var err error
	if rel.msi, rel.full, err = msiVersion(meta.Version); err != nil {
		return rel, err
	}

	var arts []struct {
		Name   string `json:"name"`
		Goos   string `json:"goos"`
		Goarch string `json:"goarch"`
		Type   string `json:"type"`
	}
	if err := readJSON(filepath.Join(dist, "artifacts.json"), &arts); err != nil {
		return rel, err
	}
	for _, a := range arts {
		base, isZip := strings.CutSuffix(a.Name, ".zip")
		if a.Type != "Archive" || a.Goos != "windows" || !isZip {
			continue
		}
		rel.pkgs = append(rel.pkgs, pkg{
			arch: a.Goarch,
			zip:  filepath.Join(dist, a.Name),
			msi:  filepath.Join(dist, base+".msi"),
		})
	}
	if len(rel.pkgs) == 0 {
		return rel, errors.New("no Windows archives in artifacts.json")
	}
	return rel, nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path) //nolint:gosec // a file in the folder this program was given
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// unzip unpacks an archive into the new folder dir.
func unzip(archive, dir string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("open %s: %w", archive, err)
	}
	defer func() { _ = z.Close() }()
	if err := os.CopyFS(dir, z); err != nil {
		return fmt.Errorf("unpack %s: %w", archive, err)
	}
	return nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("checksum: %w", err)
	}
	defer func() { _ = f.Close() }()
	return sha256Reader(f)
}

func sha256Reader(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", fmt.Errorf("checksum: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// checkChecksum compares a file with its line in checksums.txt.
func checkChecksum(checksums, path string) error {
	b, err := os.ReadFile(checksums) //nolint:gosec // a file in the folder this program was given
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	got, err := sha256File(path)
	if err != nil {
		return err
	}
	name := filepath.Base(path)
	for line := range strings.Lines(string(b)) {
		sum, n, _ := strings.Cut(strings.TrimSpace(line), "  ")
		if n != name {
			continue
		}
		if sum != got {
			return fmt.Errorf("%s: checksum is %s, checksums.txt says %s", name, got, sum)
		}
		return nil
	}
	return fmt.Errorf("%s is not in checksums.txt", name)
}

// addChecksums writes the lines of paths into checksums.txt. Lines of an
// earlier run are replaced.
func addChecksums(checksums string, paths []string) error {
	b, err := os.ReadFile(checksums) //nolint:gosec // a file in the folder this program was given
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	var out strings.Builder
	for line := range strings.Lines(string(b)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasSuffix(line, ".msi") {
			out.WriteString(line + "\n")
		}
	}
	for _, p := range paths {
		sum, err := sha256File(p)
		if err != nil {
			return err
		}
		out.WriteString(sum + "  " + filepath.Base(p) + "\n")
	}
	if err := os.WriteFile(checksums, []byte(out.String()), 0o600); err != nil { //nolint:gosec // a file in the folder this program was given
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

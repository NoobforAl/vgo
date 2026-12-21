// Command smoke checks the release archives that GoReleaser wrote to dist/.
//
// For every archive it checks the checksum, unpacks it, looks for the licence
// files and reads the binary's format and build settings. The binary for this
// computer is run ("vgo version", "vgo help"); Linux binaries are also run in
// Docker when Docker is up. Steps that cannot run here say "not run".
//
// Run it from the repository root after "make release-snapshot":
// go run ./tools/smoke
package main

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

type artifact struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Goos   string `json:"goos"`
	Goarch string `json:"goarch"`
	Type   string `json:"type"`
}

// report collects the result of every step.
type report struct {
	failed int
	notRun int
}

func (r *report) ok(name, format string, a ...any) {
	fmt.Printf("ok      %s: %s\n", name, fmt.Sprintf(format, a...))
}

func (r *report) fail(name, format string, a ...any) {
	r.failed++
	fmt.Printf("FAIL    %s: %s\n", name, fmt.Sprintf(format, a...))
}

func (r *report) skip(name, format string, a ...any) {
	r.notRun++
	fmt.Printf("not run %s: %s\n", name, fmt.Sprintf(format, a...))
}

func main() {
	dist := flag.String("dist", "dist", "GoReleaser's output folder")
	licenses := flag.String("licenses", filepath.Join("build", "licenses"), "folder the licence files were collected in")
	flag.Parse()

	if err := run(context.Background(), *dist, *licenses); err != nil {
		fmt.Fprintln(os.Stderr, "smoke:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, dist, licenses string) error {
	arts, version, err := readDist(dist)
	if err != nil {
		return err
	}
	sums, err := readChecksums(filepath.Join(dist, "checksums.txt"))
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "vgo-smoke-")
	if err != nil {
		return fmt.Errorf("make temporary folder: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	dockerArch := dockerServerArch(ctx)
	r := &report{}
	for i, a := range arts {
		dir := filepath.Join(tmp, fmt.Sprint(i))
		checkArchive(ctx, r, a, dir, version, sums, licenses, dockerArch)
	}

	fmt.Printf("\nsmoke: %d archives, %d failed steps, %d steps not run\n", len(arts), r.failed, r.notRun)
	if r.failed > 0 {
		return errors.New("some checks failed")
	}
	return nil
}

func checkArchive(ctx context.Context, r *report, a artifact, dir, version string,
	sums map[string]string, licenses, dockerArch string,
) {
	name := a.Name
	if want, ok := sums[a.Name]; !ok {
		r.fail(name, "not in checksums.txt")
	} else if got, err := sha256File(a.Path); err != nil {
		r.fail(name, "%v", err)
	} else if got != want {
		r.fail(name, "checksum is %s, checksums.txt says %s", got, want)
	} else {
		r.ok(name, "checksum")
	}

	if err := unpack(a.Path, dir); err != nil {
		r.fail(name, "unpack: %v", err)
		return
	}
	checkLicences(r, name, dir, filepath.Join(licenses, a.Goos))

	exe := "vgo"
	if a.Goos == "windows" {
		exe += ".exe"
	}
	bin := filepath.Join(dir, exe)
	if err := checkFormat(bin, a.Goos, a.Goarch); err != nil {
		r.fail(name, "binary format: %v", err)
		return
	}
	r.ok(name, "binary is %s/%s", a.Goos, a.Goarch)
	if err := checkBuildInfo(bin, a.Goos, a.Goarch, version); err != nil {
		r.fail(name, "build settings: %v", err)
	} else {
		r.ok(name, "built with CGO_ENABLED=0 and version %s", version)
	}

	if a.Goos == runtime.GOOS && a.Goarch == runtime.GOARCH {
		runChecks(ctx, r, name, version, func(ctx context.Context, args ...string) *exec.Cmd {
			return exec.CommandContext(ctx, bin, args...)
		})
	} else {
		r.skip(name, "run on this computer: it is %s/%s", runtime.GOOS, runtime.GOARCH)
	}

	if a.Goos != "linux" {
		return
	}
	switch {
	case dockerArch == "":
		r.skip(name, "run in Docker: Docker is not up")
	case dockerArch != a.Goarch:
		r.skip(name, "run in Docker: Docker runs %s machines", dockerArch)
	default:
		abs, err := filepath.Abs(dir)
		if err != nil {
			r.fail(name, "%v", err)
			return
		}
		runChecks(ctx, r, name+" in Docker", version, func(ctx context.Context, args ...string) *exec.Cmd {
			docker := []string{"run", "--rm", "--platform", "linux/" + a.Goarch,
				"-v", abs + ":/vgo:ro", "alpine:3", "/vgo/vgo"}
			return exec.CommandContext(ctx, "docker", append(docker, args...)...)
		})
	}
}

// runChecks runs "vgo version" and "vgo help" through start.
func runChecks(ctx context.Context, r *report, name, version string,
	start func(ctx context.Context, args ...string) *exec.Cmd,
) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	out, err := start(ctx, "version").CombinedOutput()
	switch {
	case err != nil:
		r.fail(name, "vgo version: %v\n%s", err, out)
	case !strings.Contains(string(out), version):
		r.fail(name, "vgo version does not print %s:\n%s", version, out)
	default:
		r.ok(name, "vgo version: %s", lineWith(out, version))
	}

	// Like "vagrant help", "vgo help" ends with status 1 after the usage.
	out, err = start(ctx, "help").CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err != nil && !errors.As(err, &exit):
		r.fail(name, "vgo help: %v", err)
	case !strings.Contains(string(out), "Usage: vgo"):
		r.fail(name, "vgo help does not print the usage:\n%s", out)
	default:
		r.ok(name, "vgo help: %s", lineWith(out, "Usage: vgo"))
	}
}

// checkLicences checks the three files NOTICE asks for and compares the
// licences/ folder with the files collected by tools/licenses.
func checkLicences(r *report, name, dir, collected string) {
	for _, f := range []string{"LICENSE", "LICENSE.vagrant", "NOTICE"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			r.fail(name, "%s is missing", f)
		}
	}
	got, err := listFiles(filepath.Join(dir, "licenses"))
	if err != nil {
		r.fail(name, "licenses folder: %v", err)
		return
	}
	if !slices.Contains(got, "go/LICENSE") {
		r.fail(name, "licenses/go/LICENSE is missing")
	}
	want, err := listFiles(collected)
	if err != nil {
		r.skip(name, "compare licences with %s: %v", collected, err)
	} else if missing := subtract(want, got); len(missing) > 0 {
		r.fail(name, "%d licence files are missing, the first is %s", len(missing), missing[0])
	}
	r.ok(name, "LICENSE, LICENSE.vagrant, NOTICE and %d files in licenses/", len(got))
}

func checkFormat(path, goos, goarch string) error {
	var arch string
	switch goos {
	case "windows":
		f, err := pe.Open(path)
		if err != nil {
			return fmt.Errorf("not a PE file: %w", err)
		}
		defer func() { _ = f.Close() }()
		arch = map[uint16]string{pe.IMAGE_FILE_MACHINE_AMD64: "amd64", pe.IMAGE_FILE_MACHINE_ARM64: "arm64"}[f.Machine]
	case "linux":
		f, err := elf.Open(path)
		if err != nil {
			return fmt.Errorf("not an ELF file: %w", err)
		}
		defer func() { _ = f.Close() }()
		if f.OSABI != elf.ELFOSABI_NONE && f.OSABI != elf.ELFOSABI_LINUX {
			return fmt.Errorf("ELF OS ABI is %v", f.OSABI)
		}
		arch = map[elf.Machine]string{elf.EM_X86_64: "amd64", elf.EM_AARCH64: "arm64"}[f.Machine]
	case "darwin":
		f, err := macho.Open(path)
		if err != nil {
			return fmt.Errorf("not a Mach-O file: %w", err)
		}
		defer func() { _ = f.Close() }()
		arch = map[macho.Cpu]string{macho.CpuAmd64: "amd64", macho.CpuArm64: "arm64"}[f.Cpu]
	default:
		return fmt.Errorf("unknown system %q", goos)
	}
	if arch != goarch {
		return fmt.Errorf("machine is %q, want %s", arch, goarch)
	}
	return nil
}

func checkBuildInfo(path, goos, goarch, version string) error {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	want := map[string]string{
		"GOOS":        goos,
		"GOARCH":      goarch,
		"CGO_ENABLED": "0",
	}
	for _, s := range info.Settings {
		if w, ok := want[s.Key]; ok {
			if s.Value != w {
				return fmt.Errorf("%s is %s, want %s", s.Key, s.Value, w)
			}
			delete(want, s.Key)
		}
	}
	for k := range want {
		return fmt.Errorf("%s is not recorded", k)
	}
	// -trimpath keeps -ldflags out of the build settings, so look for the
	// version that -X main.version wrote into the binary.
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if !bytes.Contains(b, []byte(version)) {
		return fmt.Errorf("the binary does not contain the version %s", version)
	}
	return nil
}

// readDist returns the archives listed in dist/artifacts.json and the version
// from dist/metadata.json.
func readDist(dist string) ([]artifact, string, error) {
	var all []artifact
	if err := readJSON(filepath.Join(dist, "artifacts.json"), &all); err != nil {
		return nil, "", fmt.Errorf("%w (run make release-snapshot first)", err)
	}
	var meta struct {
		Version string `json:"version"`
	}
	if err := readJSON(filepath.Join(dist, "metadata.json"), &meta); err != nil {
		return nil, "", err
	}
	var arts []artifact
	for _, a := range all {
		if a.Type == "Archive" {
			arts = append(arts, a)
		}
	}
	if len(arts) == 0 {
		return nil, "", errors.New("no archives in artifacts.json")
	}
	return arts, meta.Version, nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func readChecksums(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	defer func() { _ = f.Close() }()
	sums := map[string]string{}
	s := bufio.NewScanner(f)
	for s.Scan() {
		if sum, name, ok := strings.Cut(s.Text(), "  "); ok {
			sums[name] = sum
		}
	}
	if err := s.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return sums, nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("checksum: %w", err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("checksum %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// dockerServerArch returns the GOARCH of the Docker engine, or "" if Docker
// is not up.
func dockerServerArch(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "version", "--format", "{{.Server.Arch}}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// unpack writes a .zip or .tar.gz archive into dir. Names that would leave
// dir are refused.
func unpack(archive, dir string) error {
	root, err := os.OpenRoot(mkdir(dir))
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	defer func() { _ = root.Close() }()
	if strings.HasSuffix(archive, ".zip") {
		return unzip(archive, root)
	}
	return untar(archive, root)
}

func mkdir(dir string) string {
	_ = os.MkdirAll(dir, 0o750)
	return dir
}

func unzip(archive string, root *os.Root) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer func() { _ = z.Close() }()
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		err = writeFile(root, f.Name, rc, f.Mode())
		_ = rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func untar(archive string, root *os.Root) error {
	f, err := os.Open(archive)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("gzip: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("tar: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if err := writeFile(root, h.Name, tr, h.FileInfo().Mode()); err != nil {
			return err
		}
	}
}

func writeFile(root *os.Root, name string, r io.Reader, mode fs.FileMode) error {
	name = filepath.FromSlash(name)
	if err := root.MkdirAll(filepath.Dir(name), 0o750); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	w, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm()|0o600)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if _, err := io.Copy(w, r); err != nil {
		_ = w.Close()
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// listFiles returns the files below dir as slash-separated relative paths.
func listFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return fmt.Errorf("relative path: %w", err)
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", dir, err)
	}
	return files, nil
}

func subtract(a, b []string) []string {
	var out []string
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

// lineWith returns the first line of b that contains s. Docker may print
// lines of its own first.
func lineWith(b []byte, s string) string {
	for line := range strings.Lines(string(b)) {
		if strings.Contains(line, s) {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

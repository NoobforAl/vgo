// Command licenses collects the licence files of every module compiled into
// vgo, one folder per target operating system, for the release archives.
//
// It runs go-licenses (pinned in tools/go/go.mod) twice for each system: "check"
// fails when a module has no licence file or a licence outside the allow list,
// and "save" copies the files. It also copies the licence of Go itself, whose
// runtime and standard library are in every binary.
//
// Run it from the repository root: go run ./tools/licenses
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// allowed lists the licences a dependency may have. Keep it in step with
// docs/DEPENDENCIES.md.
const allowed = "MIT,BSD-2-Clause,BSD-3-Clause,Apache-2.0,ISC,MPL-2.0"

// The modules for one system are the same on amd64 and arm64, so the
// licences are collected per system only.
var systems = []string{"windows", "linux", "darwin"}

func main() {
	out := flag.String("out", filepath.Join("build", "licenses"), "folder to write into")
	pkg := flag.String("pkg", "./cmd/vgo", "package whose dependencies are checked")
	flag.Parse()

	if err := run(context.Background(), *out, *pkg); err != nil {
		fmt.Fprintln(os.Stderr, "licenses:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, out, pkg string) error {
	tmp, err := os.MkdirTemp("", "vgo-licenses-")
	if err != nil {
		return fmt.Errorf("make temporary folder: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	// go-licenses reads GOOS to choose the packages, so it is built for this
	// computer first and then started with each target's GOOS.
	tool := filepath.Join(tmp, "go-licenses"+exeSuffix())
	build := exec.CommandContext(ctx, "go", "build", "-modfile=tools/go/go.mod",
		"-o", tool, "github.com/google/go-licenses/v2")
	build.Env = withEnv(os.Environ(), "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
	if err := runCmd(build); err != nil {
		return fmt.Errorf("build go-licenses: %w", err)
	}

	if err := os.RemoveAll(out); err != nil {
		return fmt.Errorf("clear %s: %w", out, err)
	}

	errs := make([]error, len(systems))
	var wg sync.WaitGroup
	for i, goos := range systems {
		wg.Go(func() {
			errs[i] = collect(ctx, tool, filepath.Join(out, goos), goos, pkg)
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	fmt.Println("licenses: written to", out)
	return nil
}

// collect checks and saves the licences for one system.
func collect(ctx context.Context, tool, dir, goos, pkg string) error {
	env := withEnv(os.Environ(), "GOOS="+goos, "GOARCH=amd64", "CGO_ENABLED=0")

	check := exec.CommandContext(ctx, tool, "check", "--allowed_licenses="+allowed, pkg)
	check.Env = env
	if err := runCmd(check); err != nil {
		return fmt.Errorf("%s: a dependency has no licence file or one not allowed (%s): %w", goos, allowed, err)
	}

	save := exec.CommandContext(ctx, tool, "save", "--force", "--save_path="+dir, pkg)
	save.Env = env
	if err := runCmd(save); err != nil {
		return fmt.Errorf("%s: save licences: %w", goos, err)
	}

	goroot, goErr := exec.CommandContext(ctx, "go", "env", "GOROOT").Output()
	if goErr != nil {
		return fmt.Errorf("find GOROOT: %w", goErr)
	}
	src := filepath.Join(strings.TrimSpace(string(goroot)), "LICENSE")
	if err := copyFile(src, filepath.Join(dir, "go", "LICENSE")); err != nil {
		return fmt.Errorf("%s: copy the licence of Go: %w", goos, err)
	}

	n, err := countFiles(dir)
	if err != nil {
		return err
	}
	fmt.Printf("licenses: %s: %d files\n", goos, n)
	return nil
}

// runCmd runs c and shows its output only when it fails: go-licenses prints a
// note for every package with assembly files, which hides the useful lines.
func runCmd(c *exec.Cmd) error {
	b, err := c.CombinedOutput()
	if err != nil {
		_, _ = os.Stderr.Write(b)
		return fmt.Errorf("%s: %w", filepath.Base(c.Path), err)
	}
	return nil
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return fmt.Errorf("make folder: %w", err)
	}
	if err := os.WriteFile(dst, b, 0o600); err != nil { //nolint:gosec // dst is under the output folder this program was given
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

func countFiles(dir string) (int, error) {
	n := 0
	err := filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("count files in %s: %w", dir, err)
	}
	return n, nil
}

// withEnv returns env with the given KEY=value pairs replacing any earlier
// value of the same keys.
func withEnv(env []string, set ...string) []string {
	out := make([]string, 0, len(env)+len(set))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		keep := true
		for _, s := range set {
			if k, _, _ := strings.Cut(s, "="); strings.EqualFold(k, key) {
				keep = false
			}
		}
		if keep {
			out = append(out, kv)
		}
	}
	return append(out, set...)
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

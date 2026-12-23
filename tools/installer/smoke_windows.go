package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// msiexec ends with this when the installer itself refuses to go on.
const exitInstallFailure = 1603

// smoke checks every installer without installing it. With install it also
// installs the one for this computer, for the current user, and removes it.
func smoke(ctx context.Context, rel release, install bool) error {
	tmp, err := os.MkdirTemp("", "vgo-installer-")
	if err != nil {
		return fmt.Errorf("make temporary folder: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	tested := false
	for _, p := range rel.pkgs {
		name := filepath.Base(p.msi)
		payload := filepath.Join(tmp, p.arch)
		if err := unzip(p.zip, payload); err != nil {
			return err
		}
		if err := inspect(ctx, rel, p, payload, filepath.Join(tmp, p.arch+"-msi")); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		fmt.Printf("ok      %s: checksum, processor, version, Path and the files of the archive\n", name)
		switch {
		case p.arch != runtime.GOARCH:
			fmt.Printf("not run %s: install: this computer is %s\n", name, runtime.GOARCH)
		case !install:
			fmt.Printf("not run %s: install: only with INSTALL=1\n", name)
		default:
			if err := lifecycle(ctx, rel, p, payload, tmp); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			tested = true
		}
	}
	if install && !tested {
		return fmt.Errorf("no installer for %s to install", runtime.GOARCH)
	}
	return nil
}

// inspect reads the installer and unpacks it with an "administrative install",
// which registers nothing.
func inspect(ctx context.Context, rel release, p pkg, payload, dir string) error {
	if err := checkChecksum(rel.checksums(), p.msi); err != nil {
		return err
	}
	info, err := readMSI(p.msi)
	if err != nil {
		return err
	}
	if arch, _, _ := strings.Cut(info.template, ";"); !strings.EqualFold(arch, wixArch[p.arch]) {
		return fmt.Errorf("it is for %q, want %s", arch, wixArch[p.arch])
	}
	if info.wordCount&8 == 0 {
		return errors.New("it asks for administrator rights")
	}
	for key, want := range map[string]string{
		"ProductName": "vgo", "ProductVersion": rel.msi, "UpgradeCode": upgradeCode,
	} {
		if got := info.property[key]; got != want {
			return fmt.Errorf("%s is %q, want %q", key, got, want)
		}
	}
	// "=-Path" is: set for the user, remove on uninstall. "[~];" is: append.
	if want := map[string]string{"=-Path": "[~];[InstallFolder]"}; !maps.Equal(info.environment, want) {
		return fmt.Errorf("it changes the environment %q, want %q", info.environment, want)
	}
	if err := os.Mkdir(dir, 0o750); err != nil {
		return fmt.Errorf("make folder: %w", err)
	}
	if code, err := msiexec(ctx, "/a", p.msi, `TARGETDIR="`+dir+`"`); err != nil || code != 0 {
		return fmt.Errorf("unpack: msiexec ended with %d: %w", code, err)
	}
	return sameFiles(payload, filepath.Join(dir, "LocalApp", "Programs", "vgo"))
}

// lifecycle installs, upgrades, refuses a downgrade and uninstalls. Afterwards
// the user's settings must be what they were.
func lifecycle(ctx context.Context, rel release, p pkg, payload, tmp string) (err error) {
	found, err := installedProducts()
	if err != nil {
		return err
	}
	if len(found) > 0 {
		return fmt.Errorf("vgo is installed already (%s); the test would remove it", found[0])
	}
	before, err := readUserState()
	if err != nil {
		return err
	}
	if before.folder != nil {
		return fmt.Errorf("%s exists already; the test would change it", before.installFolder)
	}
	defer func() { err = errors.Join(err, cleanUp(ctx, before)) }()

	// A newer version with one file changed, one added and one removed.
	next, err := nextVersion(rel.msi)
	if err != nil {
		return err
	}
	newer := filepath.Join(tmp, "newer")
	if err := os.CopyFS(newer, os.DirFS(payload)); err != nil {
		return fmt.Errorf("copy files: %w", err)
	}
	if err := errors.Join(
		os.WriteFile(filepath.Join(newer, "NOTICE"), []byte("changed\n"), 0o600),
		os.WriteFile(filepath.Join(newer, "licenses", "added.txt"), []byte("added\n"), 0o600),
		os.Remove(filepath.Join(newer, "licenses", "go", "LICENSE")),
	); err != nil {
		return fmt.Errorf("change files: %w", err)
	}
	newerMSI := filepath.Join(tmp, "newer version.msi")
	if err := restoreWix(ctx); err != nil {
		return err
	}
	if err := buildMSI(ctx, newer, p.arch, next, next+"-test", newerMSI); err != nil {
		return err
	}

	step := func(name string, run func() error) error {
		if err := run(); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		fmt.Printf("ok      %s: %s\n", filepath.Base(p.msi), name)
		return nil
	}
	if err := step("install", func() error {
		if err := mustInstall(ctx, p.msi); err != nil {
			return err
		}
		if err := checkInstalled(before, payload, rel.msi, rel.version); err != nil {
			return err
		}
		return checkRuns(ctx, before.installFolder, tmp, rel.version)
	}); err != nil {
		return err
	}
	if err := step("upgrade in place", func() error {
		// A file the user changed must not get lost.
		if err := os.WriteFile(filepath.Join(before.installFolder, "LICENSE"), []byte("edited\n"), 0o600); err != nil {
			return fmt.Errorf("edit a file: %w", err)
		}
		if err := mustInstall(ctx, newerMSI); err != nil {
			return err
		}
		return checkInstalled(before, newer, next, next+"-test")
	}); err != nil {
		return err
	}
	if err := step("downgrade refused", func() error {
		code, err := msiexec(ctx, "/i", p.msi)
		if err != nil {
			return err
		}
		if code != exitInstallFailure {
			return fmt.Errorf("msiexec ended with %d, want %d", code, exitInstallFailure)
		}
		return checkInstalled(before, newer, next, next+"-test")
	}); err != nil {
		return err
	}
	return step("uninstall, everything is as before", func() error {
		products, err := installedProducts()
		if err != nil {
			return err
		}
		for _, product := range products {
			if code, runErr := msiexec(ctx, "/x", product); runErr != nil || code != 0 {
				return fmt.Errorf("msiexec ended with %d: %w", code, runErr)
			}
		}
		after, err := readUserState()
		if err != nil {
			return err
		}
		return before.compare(after)
	})
}

// cleanUp removes what a failed test left, and puts Path back if it differs.
func cleanUp(ctx context.Context, before userState) error {
	products, err := installedProducts()
	for _, product := range products {
		if code, runErr := msiexec(ctx, "/x", product); runErr != nil || code != 0 {
			err = errors.Join(err, fmt.Errorf("clean up: msiexec ended with %d: %w", code, runErr))
		}
	}
	return errors.Join(err, before.restorePath())
}

func mustInstall(ctx context.Context, msi string) error {
	code, err := msiexec(ctx, "/i", msi)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("msiexec ended with %d: %w", code, windows.Errno(code))
	}
	return nil
}

// msiexec runs Windows Installer without any window and returns its exit code.
// extra is added to the command line as it is, because msiexec has its own
// rules for quotes.
func msiexec(ctx context.Context, action, target string, extra ...string) (int, error) {
	if action != "/x" {
		abs, err := filepath.Abs(target)
		if err != nil {
			return 0, fmt.Errorf("path: %w", err)
		}
		target = abs
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "msiexec.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: strings.Join(append([]string{"msiexec.exe", action, `"` + target + `"`, "/qn", "/norestart"}, extra...), " "),
	}
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode(), nil
	}
	if err != nil {
		return 0, fmt.Errorf("msiexec: %w", err)
	}
	return 0, nil
}

// checkInstalled checks the files, Path and the one entry in Installed Apps.
func checkInstalled(before userState, payload, version, fullVersion string) error {
	if err := sameFiles(payload, before.installFolder); err != nil {
		return err
	}
	now, err := readUserState()
	if err != nil {
		return err
	}
	if err = before.checkPathAdded(now); err != nil {
		return err
	}
	if !maps.Equal(before.home, now.home) {
		return errors.New(".vgo.d changed")
	}
	products, err := installedProducts()
	if err != nil {
		return err
	}
	if len(products) != 1 {
		return fmt.Errorf("%d versions are installed, want 1", len(products))
	}
	if added := len(now.uninstall) - len(before.uninstall); added != 1 {
		return fmt.Errorf("%d new entries in Installed Apps, want 1", added)
	}
	entry, list, err := readUninstallEntry(products[0])
	if err != nil {
		return err
	}
	want := map[string]string{
		"DisplayName":     "vgo",
		"DisplayVersion":  version,
		"Publisher":       "NoobforAl",
		"Comments":        "vgo " + fullVersion,
		"InstallLocation": before.installFolder + `\`,
	}
	if !maps.Equal(entry, want) {
		return fmt.Errorf("the entry in Installed Apps is %q, want %q", entry, want)
	}
	fmt.Printf("        Installed Apps: %s, in the list of the %s\n", entry["Comments"], list)
	return nil
}

func checkRuns(ctx context.Context, folder, tmp, version string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(folder, "vgo.exe"), "version")
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(), "VGO_HOME="+filepath.Join(tmp, "home"))
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), version) {
		return fmt.Errorf("vgo version: %w\n%s", err, out)
	}
	return nil
}

// sameFiles reports the first difference between two folders.
func sameFiles(wantDir, gotDir string) error {
	want, err := readTree(wantDir)
	if err != nil {
		return err
	}
	got, err := readTree(gotDir)
	if err != nil {
		return err
	}
	for name, b := range want {
		if g, ok := got[name]; !ok {
			return fmt.Errorf("%s is missing in %s", name, gotDir)
		} else if !bytes.Equal(b, g) {
			return fmt.Errorf("%s in %s has other contents", name, gotDir)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			return fmt.Errorf("%s in %s should not be there", name, gotDir)
		}
	}
	return nil
}

func readTree(dir string) (map[string][]byte, error) {
	files := map[string][]byte{}
	fsys := os.DirFS(dir)
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		files[name] = b
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	return files, nil
}

// nextVersion returns x.y.(z+1), for the upgrade test.
func nextVersion(v string) (string, error) {
	m := versionPattern.FindStringSubmatch(v)
	if m == nil {
		return "", fmt.Errorf("version %q is not x.y.z", v)
	}
	patch, err := strconv.Atoi(m[3])
	if err != nil {
		return "", fmt.Errorf("version %q: %w", v, err)
	}
	next, _, err := msiVersion(fmt.Sprintf("%s.%s.%d", m[1], m[2], patch+1))
	return next, err
}

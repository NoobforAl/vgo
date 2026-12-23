package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// toolDir holds vgo.wxs and the .NET tool manifest that pins WiX.
const toolDir = "tools/installer"

var wixArch = map[string]string{"amd64": "x64", "arm64": "arm64"}

// Windows Installer's own checks, except these:
//   - ICE38, ICE64 and ICE91 want registry entries for every file and folder in
//     a user's profile, for profiles that roam. LocalAppData does not roam, and
//     vgo is never installed per machine.
//   - ICE61 warns that the same version may replace itself, which is wanted.
var skippedChecks = []string{"ICE38", "ICE61", "ICE64", "ICE91"}

func buildAll(ctx context.Context, rel release) error {
	tmp, err := os.MkdirTemp("", "vgo-installer-")
	if err != nil {
		return fmt.Errorf("make temporary folder: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	if err := restoreWix(ctx); err != nil {
		return err
	}
	var built []string
	for _, p := range rel.pkgs {
		// The files come out of the archive, so both ship the same bytes.
		if err := checkChecksum(rel.checksums(), p.zip); err != nil {
			return err
		}
		payload := filepath.Join(tmp, p.arch)
		if err := unzip(p.zip, payload); err != nil {
			return err
		}
		if err := buildMSI(ctx, payload, p.arch, rel.msi, rel.version, p.msi); err != nil {
			return err
		}
		if err := validateMSI(ctx, p.msi); err != nil {
			return err
		}
		built = append(built, p.msi)
		fmt.Printf("installer: %s, version %s for Windows Installer, not signed\n", p.msi, rel.msi)
	}
	return addChecksums(rel.checksums(), built)
}

func restoreWix(ctx context.Context) error {
	if runtime.GOOS != "windows" {
		return errors.New("WiX builds installers on Windows only")
	}
	return dotnet(ctx, "tool", "restore")
}

// buildMSI makes one installer from the files in payload.
func buildMSI(ctx context.Context, payload, arch, version, fullVersion, out string) error {
	platform, ok := wixArch[arch]
	if !ok {
		return fmt.Errorf("no installer for %s", arch)
	}
	payload, err := filepath.Abs(payload)
	if err != nil {
		return fmt.Errorf("path: %w", err)
	}
	if out, err = filepath.Abs(out); err != nil {
		return fmt.Errorf("path: %w", err)
	}
	return dotnet(ctx, "wix", "build", "-arch", platform,
		"-d", "Version="+version, "-d", "FullVersion="+fullVersion, "-d", "Payload="+payload,
		"-pdbtype", "none", "-out", out, "vgo.wxs")
}

func validateMSI(ctx context.Context, msi string) error {
	msi, err := filepath.Abs(msi)
	if err != nil {
		return fmt.Errorf("path: %w", err)
	}
	args := []string{"wix", "msi", "validate"}
	for _, ice := range skippedChecks {
		args = append(args, "-sice", ice)
	}
	return dotnet(ctx, append(args, msi)...)
}

func dotnet(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "dotnet", args...)
	cmd.Dir = filepath.FromSlash(toolDir)
	cmd.Env = append(os.Environ(),
		// WiX 5 was built for .NET 6; run it on the newest .NET there is.
		"DOTNET_ROLL_FORWARD=LatestMajor",
		"DOTNET_CLI_TELEMETRY_OPTOUT=1", "DOTNET_NOLOGO=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("dotnet %s: %w\n%s", strings.Join(args, " "), err, out)
	}
	return nil
}

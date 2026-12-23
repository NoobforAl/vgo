package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	wingetID     = "NoobforAl.vgo"
	wingetSchema = "1.10.0"
)

// writeWinget writes the three manifest files that the winget community
// repository wants. Everything in them must be true when they are written, so a
// snapshot is refused and each installer is downloaded from its final address
// and compared with the one in dist/. Nothing is sent anywhere.
func writeWinget(ctx context.Context, client *http.Client, rel release, base, out string) error {
	if !rel.full {
		return fmt.Errorf("%s is not a release; winget manifests are for x.y.z versions", rel.version)
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("-url must be the https:// address of the folder with the release files")
	}

	var installers strings.Builder
	for _, p := range rel.pkgs {
		if err := checkChecksum(rel.checksums(), p.msi); err != nil {
			return err
		}
		sum, err := sha256File(p.msi)
		if err != nil {
			return err
		}
		link := u.JoinPath(filepath.Base(p.msi)).String()
		if err = checkDownload(ctx, client, link, sum); err != nil {
			return err
		}
		product, err := productCode(p.msi)
		if err != nil {
			return err
		}
		fmt.Fprintf(&installers, "- Architecture: %s\n  InstallerUrl: %q\n  InstallerSha256: %s\n  ProductCode: %q\n",
			wixArch[p.arch], link, strings.ToUpper(sum), product)
	}

	head := func(kind string) string {
		return fmt.Sprintf("# yaml-language-server: $schema=https://aka.ms/winget-manifest.%s.%s.schema.json\n"+
			"PackageIdentifier: %s\nPackageVersion: %s\n", kind, wingetSchema, wingetID, rel.version)
	}
	tail := func(kind string) string {
		return fmt.Sprintf("ManifestType: %s\nManifestVersion: %s\n", kind, wingetSchema)
	}
	files := map[string]string{
		wingetID + ".yaml": head("version") + "DefaultLocale: en-US\n" + tail("version"),
		wingetID + ".installer.yaml": head("installer") +
			"InstallerType: wix\nScope: user\nUpgradeBehavior: install\nCommands:\n- vgo\nInstallers:\n" +
			installers.String() + tail("installer"),
		wingetID + ".locale.en-US.yaml": head("defaultLocale") +
			"PackageLocale: en-US\nPublisher: NoobforAl\nPackageName: vgo\nLicense: MIT\n" +
			"ShortDescription: Unofficial Go implementation of HashiCorp Vagrant\n" + tail("defaultLocale"),
	}
	dir := filepath.Join(out, rel.version)
	if err := os.MkdirAll(dir, 0o750); err != nil { //nolint:gosec // under the folder this program was given
		return fmt.Errorf("make folder: %w", err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil { //nolint:gosec // as above
			return fmt.Errorf("write: %w", err)
		}
	}
	fmt.Printf("installer: winget manifests written to %s; nothing was published\n", dir)
	return nil
}

func checkDownload(ctx context.Context, client *http.Client, link, want string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil) //nolint:gosec // the address is the one on the command line
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	resp, err := client.Do(req) //nolint:gosec // as above
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s; publish the release first", link, resp.Status)
	}
	got, err := sha256Reader(resp.Body)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s at that address is not the file in dist/: its checksum is %s, want %s",
			path.Base(link), got, want)
	}
	return nil
}

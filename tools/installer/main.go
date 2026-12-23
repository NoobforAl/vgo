// Command installer makes the Windows installers (.msi) from the release
// archives in dist/, checks them, and writes winget manifests for them. The
// installer itself is described in vgo.wxs; the reasons are in ADR-043.
//
//	go run ./tools/installer build
//	go run ./tools/installer smoke [-install]
//	go run ./tools/installer winget -url https://.../releases/download/v1.2.3
//
// Run it from the repository root on Windows, after "make release-snapshot".
// Building needs a .NET SDK; WiX is pinned in .config/dotnet-tools.json.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const usage = "usage: installer build | smoke [-install] | winget -url <download folder>"

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "installer:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	flags := flag.NewFlagSet(args[0], flag.ExitOnError)
	dist := flags.String("dist", "dist", "GoReleaser's output folder")
	var install bool
	var url string
	switch args[0] {
	case "build":
	case "smoke":
		flags.BoolVar(&install, "install", false,
			"also install, upgrade and uninstall vgo for the current user")
	case "winget":
		flags.StringVar(&url, "url", "", "address of the folder the release files are downloaded from")
	default:
		return errors.New(usage)
	}
	if err := flags.Parse(args[1:]); err != nil {
		return fmt.Errorf("arguments: %w", err)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q; %s", flags.Arg(0), usage)
	}

	rel, err := readRelease(*dist)
	if err != nil {
		return err
	}
	switch args[0] {
	case "build":
		return buildAll(ctx, rel)
	case "smoke":
		return smoke(ctx, rel, install)
	default:
		client := &http.Client{Timeout: 10 * time.Minute}
		return writeWinget(ctx, client, rel, url, filepath.Join(*dist, "winget"))
	}
}

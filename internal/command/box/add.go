// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package box

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/pflag"

	store "github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/download"
)

const addBanner = "add [options] <name, url, or path>"

func add(ctx context.Context, s *session) (int, error) {
	var req store.AddRequest
	var provider, checksum, checksumType string
	var ignoreSpace bool

	fs := pflag.NewFlagSet("box add", pflag.ContinueOnError)
	fs.BoolVarP(&req.Clean, "clean", "c", false, "Clean any temporary download files")
	fs.BoolVarP(&req.Force, "force", "f", false, "Overwrite an existing box if it exists")
	fs.BoolVar(&req.LocationTrusted, "location-trusted", false, "Send the same credentials to the hosts it redirects to")
	fs.StringVarP(&req.Architecture, "architecture", "a", "", "Architecture the box should satisfy")
	fs.StringVar(&provider, "provider", "", "Provider the box should satisfy")
	fs.StringVar(&req.Version, "box-version", "", "Constrain version of the added box")
	fs.StringVar(&checksum, "checksum", "", "Checksum for the box")
	fs.StringVar(&checksumType, "checksum-type", "", "Checksum type (md5, sha1, sha256, sha384, sha512)")
	fs.StringVar(&req.Name, "name", "", "Name of the box")
	fs.BoolVar(&ignoreSpace, "ignore-disk-space", false, "Continue even if the disk looks too small")
	tls := tlsFlags(fs)

	args, done, err := s.parse(fs, addBanner)
	if err != nil || done {
		return exit(err), err
	}
	switch len(args) {
	case 1:
		req.Sources = args
	case 2:
		if req.Name != "" && req.Name != args[0] {
			return 1, invalid(addBanner)
		}
		req.Name, req.Sources = args[0], args[1:]
	default:
		return 1, invalid(addBanner)
	}
	if req.Checksum, err = parseChecksum(checksum, checksumType); err != nil {
		return 1, err
	}
	if provider != "" {
		req.Providers = []string{provider}
	}
	req.TLS = *tls
	s.interact(&req, ignoreSpace)

	if err = s.prepare(); err != nil {
		return 1, err
	}
	added, err := s.store.Add(ctx, req)
	if err != nil {
		return 1, err //nolint:wrapcheck // already a message for the user
	}
	s.inv.UI.Prefixed("box").Success("Successfully added box " + describe(added) + "!")
	return 0, nil
}

func exit(err error) int {
	if err != nil {
		return 1
	}
	return 0
}

func parseChecksum(value, kind string) (download.Checksum, error) {
	switch {
	case value == "" && kind == "":
		return download.Checksum{}, nil
	case value != "" && kind != "":
		value = kind + ":" + value
	case !strings.Contains(value, ":"):
		return download.Checksum{}, errChecksumPair
	}
	sum, err := store.ParseChecksum(value)
	if err != nil {
		return download.Checksum{}, err //nolint:wrapcheck // already a message for the user
	}
	return sum, nil
}

// interact gives an add its ways to talk to the user.
func (s *session) interact(req *store.AddRequest, ignoreSpace bool) {
	ui := s.inv.UI.Prefixed("box")
	req.Report = ui.Info
	req.Confirm = s.confirm(ignoreSpace)
	if ui.Interactive() {
		req.Choose = s.choose
	}
}

func (s *session) choose(_ context.Context, providers []string) (string, error) {
	var b strings.Builder
	b.WriteString("This box can work with several providers:\n")
	for i, p := range providers {
		fmt.Fprintf(&b, "%d) %s\n", i+1, p)
	}
	s.inv.UI.Output(b.String())
	answer, err := s.inv.UI.Ask("Enter your choice: ")
	if err != nil {
		return "", fmt.Errorf("ask for a provider: %w", err)
	}
	answer = strings.TrimSpace(answer)
	if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(providers) {
		return providers[n-1], nil
	}
	if slices.Contains(providers, answer) {
		return answer, nil
	}
	return "", store.ErrProviderRequired.With("providers", strings.Join(providers, ", "))
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

func checkFile(p *config.Provisioner) error {
	invalid := func(reason string) error {
		return ErrInvalid.With("provisioner", label(p)).With("reason", reason)
	}
	source, destination := p.File.Source.V, p.File.Destination.V
	switch {
	case source == "" || destination == "":
		return invalid("source and destination are required")
	case strings.ContainsFunc(destination, unicode.IsControl):
		return invalid("destination must not hold control characters")
	case strings.HasPrefix(destination, "~") && destination != "~" && !strings.HasPrefix(destination, "~/"):
		return ErrUnsupported.With("provisioner", label(p)).With("what", "the home of another user in destination").
			With("reason", "Only \"~\" and \"~/...\" are expanded.")
	}
	return nil
}

// file copies a file or a directory into the machine.
func (s provisioning) file(ctx context.Context, t core.ProvisionTarget, p *config.Provisioner) error {
	source, destination := p.File.Source.V, p.File.Destination.V
	if t.Machine.Config().UsesWinRM() {
		destination = strings.ReplaceAll(destination, `\`, "/")
	}
	from, err := s.hostPath(t.Machine.ProjectDir(), source)
	if err != nil {
		return err
	}
	info, err := os.Stat(from)
	if err != nil {
		return ErrInvalid.With("provisioner", label(p)).With("reason", "the source cannot be read").Wrap(err)
	}
	// Vagrant's rule for a directory: its contents are copied when the source
	// ends with "." or the destination does not end with "/".
	written := filepath.ToSlash(source)
	if info.IsDir() && (strings.HasSuffix(written, ".") ||
		!strings.HasSuffix(destination, "/") && !strings.HasSuffix(written, "/.")) {
		from = strings.TrimRight(from, string(filepath.Separator)) + string(filepath.Separator) + "."
	}
	t.Machine.UI().Detail(source + " => " + destination)
	return t.Communicator.Upload(ctx, from, destination) //nolint:wrapcheck // the communicator says what failed
}

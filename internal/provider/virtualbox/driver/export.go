// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package driver

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// Export writes the machine as an appliance: ovf, and its disks beside it. The
// machine must be powered off; VirtualBox changes nothing on it. percent, if not
// nil, is told how far the export is.
//
// As Vagrant does, a failed export is tried again, because VirtualBox may still
// hold the lock of a machine that just stopped. The first failure is reported.
func (d *Driver) Export(ctx context.Context, uuid, ovf string, percent func(int)) error {
	if !ValidID(uuid) {
		return ErrInvalidID.With("uuid", strconv.Quote(uuid))
	}
	var first error
	for n := 1; ; n++ {
		// Unlike an import, an export reads nothing before its percentages.
		err := d.stream(ctx, &progressWriter{report: percent, importing: true}, "export", uuid, "--output", ovf)
		if err == nil {
			return nil
		}
		if first == nil {
			first = err
		}
		if n == attempts || !errors.Is(err, ErrCommand) || notFound(err) || strings.Contains(err.Error(), "VERR_ALREADY_EXISTS") {
			return first
		}
		if waitErr := d.wait(ctx, retryDelay); waitErr != nil {
			return errors.Join(waitErr, first)
		}
	}
}

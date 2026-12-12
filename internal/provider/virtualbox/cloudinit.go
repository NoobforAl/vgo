// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

// config.vm.cloud_init: before the boot, the user data goes on a seed image
// labelled "cidata" (the NoCloud source of cloud-init), which configureStorage
// attaches as a DVD; after the boot, vgo waits for cloud-init.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui"
)

const (
	// cloudInitDone names the machine that cloud-init has finished in.
	cloudInitDone = "action_cloud_init"
	// cloudInitLabel is the volume label cloud-init looks for.
	cloudInitLabel       = "cidata"
	cloudInitWaitCommand = "cloud-init status --wait"
)

// cloudInitKey carries the seed image of this "up" to configureStorage.
var cloudInitKey = action.NewKey[string]()

var (
	// ErrCloudInitNotFound means there is nothing to wait for in the guest.
	ErrCloudInitNotFound = vagrantError("cloud_init_not_found", "CloudInitNotFound",
		"cloud-init is not found. Please ensure that cloud-init is installed and\n"+
			"available on path for guest '%{guest_name}'.")
	// ErrCloudInitFailed means cloud-init did not do its work.
	ErrCloudInitFailed = vagrantError("cloud_init_command_failed", "CloudInitCommandFailed",
		"cloud init command '%{cmd}' failed on guest '%{guest_name}'.")
)

// unsupportedCloudInit lists the cloud_init entries "up" cannot carry out.
func unsupportedCloudInit(vm *config.VM, add func(source.Pos, string, ...any)) {
	for _, c := range vm.CloudInits {
		if c.Type != "user_data" {
			add(c.Pos, "config.vm.cloud_init of type %q", c.Type)
		}
		if c.Path.State != config.Set && c.Inline.State != config.Set {
			add(c.Pos, "config.vm.cloud_init without path or inline")
		}
		if name, ok := c.Filename.Get(); ok && strings.ContainsAny(name, "\r\n") {
			add(c.Filename.Pos, "a line break in content_disposition_filename")
		}
	}
}

// cloudInitFinished reports whether cloud-init has already run in this machine.
func cloudInitFinished(s *session) (bool, error) {
	data, err := s.m.Data().ReadFile(cloudInitDone)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read whether cloud-init has run: %w", err)
	}
	return strings.TrimSpace(string(data)) == s.id(), nil
}

// cloudInitSetup writes the seed image of a machine about to boot.
func (p *provider) cloudInitSetup() action.Step {
	return step("cloud_init_setup", func(_ context.Context, r *action.Run, s *session) error {
		vm := &s.m.Config().VM
		done, err := cloudInitFinished(s)
		if err != nil {
			return err
		}
		if done && vm.CloudInitFirstBootOnly.V {
			if len(vm.CloudInits) > 0 {
				s.m.UI().Detail("cloud-init ran on the first boot of this machine and is not set up again\n" +
					"(config.vm.cloud_init_first_boot_only).")
			}
			return nil
		}
		// Whatever it says is about an earlier boot or another machine.
		if err = s.m.Data().RemoveFile(cloudInitDone); err != nil {
			return err
		}
		if len(vm.CloudInits) == 0 {
			return nil
		}
		s.m.UI().Info("Preparing user data for cloud-init...")
		path, err := p.writeSeed(s, vm.CloudInits)
		if err != nil {
			return err
		}
		cloudInitKey.Set(r, path)
		return nil
	})
}

// writeSeed writes the seed image into the data of the machine and returns its
// path. The name follows from the content, so that VirtualBox never takes a new
// image for one it has seen, and the same configuration makes no new one.
func (p *provider) writeSeed(s *session, entries []*config.CloudInit) (string, error) {
	data, err := p.userData(entries)
	if err != nil {
		return "", err
	}
	meta := "---\ninstance-id: i-" + strings.ReplaceAll(s.id(), "-", "") + "\n"
	image, err := isoImage(cloudInitLabel, []isoFile{
		{name: "meta-data", data: []byte(meta)},
		{name: "user-data", data: data},
	})
	if err != nil {
		return "", fmt.Errorf("make the cloud-init image: %w", err)
	}
	sum := sha256.Sum256(image)
	name := "cloud_init-" + hex.EncodeToString(sum[:8]) + ".iso"
	path := filepath.Join(s.m.Data().Dir(), name)
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, image) { //nolint:gosec // vgo's own file
		return path, nil
	}
	if err := s.m.Data().WriteFile(name, image); err != nil {
		return "", fmt.Errorf("write the cloud-init image: %w", err)
	}
	return path, nil
}

// userData is the MIME multipart message of all entries, as Vagrant makes it,
// with the closing delimiter MIME asks for.
func (p *provider) userData(entries []*config.CloudInit) ([]byte, error) {
	parts := make([]string, 0, len(entries))
	all := sha256.New()
	for _, c := range entries {
		content := c.Inline.V
		if path, ok := c.Path.Get(); ok {
			full, err := p.expand(path)
			if err != nil {
				return nil, err
			}
			data, err := os.ReadFile(full) //nolint:gosec // the user names the file
			if err != nil {
				return nil, fmt.Errorf("read the cloud_init file %q: %w", full, err)
			}
			content = string(data)
		}
		header := "Content-Type: " + c.ContentType.V + "\n"
		if name, ok := c.Filename.Get(); ok && name != "" {
			header += "Content-Disposition: attachment; filename=\"" +
				strings.ReplaceAll(filepath.Base(name), `"`, `\"`) + "\"\n"
		}
		part := header + "\n" + content
		parts = append(parts, part)
		// The writer of a hash never fails.
		_, _ = fmt.Fprintf(all, "%d:%s", len(part), part)
	}
	// Taken from the content: it cannot occur in it, and does not change.
	mark := hex.EncodeToString(all.Sum(nil))[:24]
	boundary := "Boundary_" + mark

	var out strings.Builder
	fmt.Fprintf(&out, "Content-ID: <%s@vgo.local>\nContent-Type: multipart/mixed; boundary=%s\nMIME-Version: 1.0\n",
		mark, boundary)
	for i, part := range parts {
		fmt.Fprintf(&out, "\n--%s\nContent-ID: <%d.%s@vgo.local>\n%s", boundary, i, mark, part)
	}
	fmt.Fprintf(&out, "\n--%s--\n", boundary)
	return []byte(out.String()), nil
}

// cloudInitWait waits for cloud-init, and records that it ran.
func (p *provider) cloudInitWait() action.Step {
	return step("cloud_init_wait", func(ctx context.Context, _ *action.Run, s *session) error {
		done, err := cloudInitFinished(s)
		if err != nil || done {
			return err
		}
		if len(s.m.Config().VM.CloudInits) > 0 {
			s.task.Describe("Waiting for cloud-init")
			wait, cancel := interruptible(ctx)
			defer cancel()
			if err := awaitCloudInit(wait, s.comm, s.m.Name(), s.m.UI()); err != nil {
				return orInterrupted(ctx, err)
			}
		}
		if err := s.m.Data().WriteFile(cloudInitDone, []byte(s.id())); err != nil {
			return fmt.Errorf("record that cloud-init has run: %w", err)
		}
		return nil
	})
}

// awaitCloudInit asks the guest whether cloud-init is done, and waits.
func awaitCloudInit(ctx context.Context, c core.Communicator, machine string, u ui.UI) error {
	if c == nil {
		return errNoSession
	}
	status, err := c.Execute(ctx, core.GuestCommand{Line: "command -v cloud-init"})
	if err != nil {
		return fmt.Errorf("look for cloud-init in the guest: %w", err)
	}
	if status != 0 {
		return ErrCloudInitNotFound.With("guest_name", machine)
	}
	u.Output("Waiting for cloud init to finish running")
	status, err = c.Execute(ctx, core.GuestCommand{Line: cloudInitWaitCommand, Sudo: true})
	if err != nil {
		return fmt.Errorf("wait for cloud-init: %w", err)
	}
	if status != 0 {
		return ErrCloudInitFailed.With("cmd", cloudInitWaitCommand).With("guest_name", machine)
	}
	return nil
}

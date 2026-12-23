// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/guest"
)

// What the chef, puppet, salt and cfengine provisioners share.

const (
	// Of files that only the superuser of the machine may read.
	private = "0600"
	public  = "0644"
	program = "0700"
	// A shell gets its commands from its input, which a program must not read.
	noInput = " </dev/null"
	// cleanupTime bounds the removal of secrets, also after an interrupt.
	cleanupTime = 30 * time.Second
)

// aside runs what has to be done also when ctx has ended.
func aside(ctx context.Context, do func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTime)
	defer cancel()
	return do(ctx)
}

// remove deletes files of root in the machine.
func (in inside) remove(ctx context.Context, what string, names ...string) error {
	return aside(ctx, func(ctx context.Context) error {
		return in.sudo(ctx, what, "rm -rf -- "+strings.Join(quoted(names), " "))
	})
}

// scratch makes an empty directory that only its owner can enter: the login
// user, or the superuser.
func (in inside) scratch(ctx context.Context, parent string, sudo bool) (string, error) {
	const what = "make a temporary directory"
	line := "mktemp -d"
	if parent != "" {
		line = "mkdir -p -- " + quote(parent) + " && mktemp -d " + quote(path.Join(parent, "vgo.XXXXXXXX"))
	}
	dir, err := in.output(ctx, what, line, sudo)
	if err != nil {
		return "", err
	}
	if !path.IsAbs(dir) || path.Clean(dir) == "/" || strings.ContainsAny(dir, "\n\r") {
		return "", ErrInvalid.With("provisioner", label(in.p)).
			With("reason", fmt.Sprintf("the machine named %q as a temporary directory", dir))
	}
	return dir, nil
}

// put copies a file of this computer to a place in the machine, where it belongs
// to root and has the mode. On the way nobody but the login user can read it.
func (in inside) put(ctx context.Context, what, from, to, mode string) (err error) {
	dir, err := in.scratch(ctx, "", false)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, in.remove(ctx, "remove a temporary directory", dir)) }()
	held := path.Join(dir, "file")
	if err := in.t.Communicator.Upload(ctx, from, held); err != nil {
		return err //nolint:wrapcheck // the communicator says what failed
	}
	return in.sudo(ctx, what, "mkdir -p -- "+quote(path.Dir(to))+
		" && install -m "+mode+" -o 0 -g 0 -- "+quote(held)+" "+quote(to))
}

// write is put for a text.
func (in inside) write(ctx context.Context, what, text, to, mode string) (err error) {
	local, err := temporary([]byte(text))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(local)) }()
	return in.put(ctx, what, local, to, mode)
}

// secretFile makes the path of a secret absolute and keeps what the file holds
// out of the output.
func (s provisioning) secretFile(in inside, setting, name string) (string, error) {
	at, err := s.hostPath(in.t.Machine.ProjectDir(), name)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(at) // #nosec G304 -- the project names its own file
	if err != nil {
		return "", ErrInvalid.With("provisioner", label(in.p)).With("reason", setting+" cannot be read").Wrap(err)
	}
	if s.Scrubber != nil {
		for line := range strings.Lines(string(data)) {
			// The lines around a key are the same in every key.
			if line = strings.TrimSpace(line); len(line) >= 8 && !strings.HasPrefix(line, "-----") {
				s.Scrubber.Add(line)
			}
		}
	}
	return at, nil
}

// folders checks that the synced folders of a provisioner are in the machine,
// and warns of those left out because they are not on this computer.
func (in inside) folders(ctx context.Context, all ...config.ToolFolder) error {
	for _, f := range all {
		switch {
		case f.InGuest:
			continue
		case f.Missing:
			in.ui.Warn("The directory " + f.Path + " does not exist on this computer, so it is left out.")
			continue
		}
		there, err := in.test(ctx, "test -d "+quote(f.Guest), true)
		if err != nil {
			return err
		}
		if !there {
			return ErrFolders.With("provisioner", label(in.p)).With("path", f.Guest)
		}
	}
	return nil
}

// variables writes environment variables as they stand before a command.
func variables(all []config.EnvVar) string {
	var out strings.Builder
	for _, e := range all {
		out.WriteString(e.Name + "=" + quote(e.Value) + " ")
	}
	return out.String()
}

// packaged reports whether the vendors make packages for the system.
func (in inside) packaged() bool {
	switch guest.Family(in.t.Guest.Name()) {
	case guest.Debian, guest.Ubuntu, guest.SUSE,
		guest.RedHat, guest.CentOS, guest.Rocky, guest.Alma, guest.Fedora, guest.Amazon:
		return true
	}
	return false
}

// needCurl installs curl where it is missing.
func (in inside) needCurl(ctx context.Context, software string) error {
	there, err := in.test(ctx, "command -v curl >/dev/null", true)
	if err != nil || there {
		return err
	}
	const what = "install curl"
	switch name := in.t.Guest.Name(); guest.Family(name) {
	case guest.Debian, guest.Ubuntu:
		return in.sudo(ctx, what, apt+"update -y -qq", apt+"install -y -qq ca-certificates curl")
	case guest.RedHat, guest.CentOS, guest.Rocky, guest.Alma, guest.Fedora, guest.Amazon:
		manager, managerErr := rpmManager(ctx, in)
		if managerErr != nil {
			return managerErr
		}
		return in.sudo(ctx, what, manager+" -y install curl")
	case guest.SUSE:
		return in.sudo(ctx, what, "zypper -n -q install curl")
	default:
		return ErrInstall.With("provisioner", label(in.p)).With("software", software).With("guest", name).
			With("supported", packagedGuests)
	}
}

const packagedGuests = "debian, ubuntu, redhat, centos, rocky, alma, fedora, amazon and suse"

// SPDX-License-Identifier: MIT

package cli

import (
	"errors"

	"github.com/NoobforAl/vgo/internal/apperr"
)

// vgo has to support every feature of real Vagrant. These are not implemented
// right now:
//
//   - Commands: cap, cloud, login; "provider --install", "up --install-provider";
//     "plugin" update, repair, expunge and license; "rsync-auto --no-poll"; rdp
//     from Linux and macOS; "package" with Hyper-V and libvirt; "upload" with
//     --temporary or --compress to a Windows guest; ERB templates for "init".
//   - Configuration: winssh, windows, solaris, solaris11, smartos, vm.clone,
//     vm.base_address, vm.box_download_options, some of config.ssh, winrm.codepage;
//     Ruby code in a Vagrantfile, which vgo reads and never runs (ADR-005).
//   - Triggers: Ruby, :hook, :command, action classes, run_remote.reboot.
//   - VirtualBox: linked clones, floppy disks, forwarded ports on other adapters,
//     destroy_unused_network_interfaces, host-only networks with 7.0 on macOS.
//   - Hyper-V: what ErrUnsupported of the provider lists.
//   - libvirt: forwarded ports, public networks, extra disks, UEFI, arm64, NFS
//     folders. Needs a Linux computer with KVM.
//   - Docker: Compose, a host VM, registry logins, building from git, links.
//   - Provisioners: post_install_provision, podman.kubic, Chef's delete_node and
//     delete_client; Ansible, Chef, Puppet and Salt over WinRM.
//   - Guests: networks, rsync, keys and SMB on Windows; NFS on BSD and Solaris.
//   - WinRM with Kerberos, and with providers other than VirtualBox; active FTP.
//
// Such an error has the code apperr.CodeNotImplemented, or its NotImplemented
// field set. It travels as every other error does, so that the machines are
// cleaned up and all messages are shown, and then ends the program here.

// notImplemented is what the program panics with. The message of the error,
// which can hold secrets, was shown before and is not repeated.
type notImplemented struct{}

// Error implements error.
func (notImplemented) Error() string {
	return "not implemented right now (see the message above), " +
		"but vgo has to support all features of real Vagrant"
}

var errNotImplemented = apperr.New(apperr.CodeNotImplemented, "not implemented")

// panicIfNotImplemented ends the program if err comes from a feature of Vagrant
// that vgo does not have yet. Call it after err was shown.
func panicIfNotImplemented(err error) {
	if errors.Is(err, errNotImplemented) {
		panic(notImplemented{})
	}
}

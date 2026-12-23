// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// AutoID is the map_uid and map_gid that stand for the owner of the host folder.
const AutoID = "auto"

// NFS holds the "nfs" settings, for every synced folder of that type.
type NFS struct {
	Functional      Value[bool]
	MapUID, MapGID  Value[string] // nil maps to nobody in particular
	VerifyInstalled Value[bool]
}

var nfsFields = fields[NFS]{
	key("functional", func(n *NFS) *Value[bool] { return &n.Functional }, readBool),
	key("map_uid", func(n *NFS) *Value[string] { return &n.MapUID }, readText),
	key("map_gid", func(n *NFS) *Value[string] { return &n.MapGID }, readText),
	key("verify_installed", func(n *NFS) *Value[bool] { return &n.VerifyInstalled }, readBool),
}

func (n *NFS) finalize() {
	boolDefault(&n.Functional, true)
	boolDefault(&n.VerifyInstalled, true)
	for _, id := range []*Value[string]{&n.MapUID, &n.MapGID} {
		if id.State == Unset {
			*id = set(AutoID, source.Pos{})
		}
	}
}

// SMB holds the "smb" settings.
type SMB struct {
	Functional Value[bool]
}

var smbFields = fields[SMB]{
	key("functional", func(s *SMB) *Value[bool] { return &s.Functional }, readBool),
}

func (s *SMB) finalize() { boolDefault(&s.Functional, true) }

// boxNFSSettings say whose rights a machine gets on this computer. A box is
// downloaded from others, so its Vagrantfile may not set them (ADR-034).
var boxNFSSettings = []string{"map_uid", "map_gid"}

// hostFolderOptions are the options of a synced folder that open this computer
// or name an account of it. A box may not set them, with or without the prefix
// of a type, nor change the type with one.
var hostFolderOptions = []string{
	"map_uid", "map_gid", "nfs_export", "linux__nfs_options", "bsd__nfs_options",
	"smb_username", "smb_password", "smb_host", "smb_id",
}

// hostFolderOption reports an option a box may not set.
func hostFolderOption(name string) bool {
	if slices.Contains(hostFolderOptions, name) {
		return true
	}
	kind, option, scoped := strings.Cut(name, "__")
	return scoped && slices.Contains(folderTypes, kind) &&
		(option == "type" || slices.Contains(hostFolderOptions, option))
}

// networkFolder reports the types that open a folder of this computer to the
// network of the machine.
func networkFolder(kind string) bool { return kind == "nfs" || kind == "smb" }

// boxFolderTypes takes "nfs" and "smb" out of the types a box allows, which are
// also those vgo chooses from: they would then be used for your own folders.
func (d *decoder) boxFolderTypes(vm *VM, pos source.Pos) {
	if !slices.ContainsFunc(vm.AllowedSyncedFolderTypes.V, networkFolder) {
		return
	}
	vm.AllowedSyncedFolderTypes = Value[[]string]{}
	d.warnf(pos, "vm.allowed_synced_folder_types in a box Vagrantfile is ignored, because it names \"nfs\" or \"smb\", "+
		"which act on this computer; set it in your own Vagrantfile")
}

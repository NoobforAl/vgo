package pluginstore

import (
	"slices"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/config/source"
)

// Kind is a sort of thing a plugin can add to vgo.
type Kind string

// The kinds, named as "vgo plugin create --type" names them.
const (
	Command      Kind = "command"
	Provisioner  Kind = "provisioner"
	SyncedFolder Kind = "synced-folder"
	Provider     Kind = "provider"
)

// The types that the configuration accepts without a plugin. A test keeps these
// lists equal to those of internal/config.
var (
	builtinProvisioners = []string{
		"shell", "file", "ansible", "ansible_local", "cfengine", "chef_apply", "chef_client",
		"chef_solo", "chef_zero", "container", "docker", "podman", "puppet", "puppet_server", "salt",
	}
	builtinFolders = []string{"virtualbox", "nfs", "rsync", "smb", "docker"}
)

// Builtin reports whether vgo itself has something of the kind by that name,
// which a plugin cannot replace. For a command an alias counts too.
func Builtin(kind Kind, name string) bool {
	switch kind {
	case Command:
		return cli.IsBuiltin(name)
	case Provisioner:
		return slices.Contains(builtinProvisioners, name)
	case SyncedFolder:
		return slices.Contains(builtinFolders, name)
	case Provider:
		return source.BuiltinProvider(name)
	}
	return false
}

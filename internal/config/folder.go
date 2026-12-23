// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

var folderTypes = []string{"virtualbox", "nfs", "rsync", "smb", "docker"}

// SyncedFolder is one vm.synced_folder entry. Defaults that belong to one type,
// such as the rsync arguments, are left to its implementation.
type SyncedFolder struct {
	Name string // the name option, else the guest path as written
	Pos  source.Pos

	HostPath  Value[string]
	GuestPath Value[string]
	Type      Value[string] // unset: chosen when the machine runs
	Disabled  Value[bool]
	Create    Value[bool]
	ID        Value[string]

	Owner          Value[string]
	Group          Value[string]
	MountOptions   Value[[]string]
	HostPathExact  Value[bool]
	Automount      Value[bool]
	SymlinksCreate Value[bool] // SharedFoldersEnableSymlinksCreate

	RsyncArgs      Value[[]string]
	RsyncExclude   Value[[]string]
	RsyncAuto      Value[bool]
	RsyncChown     Value[bool]
	RsyncOwnership Value[bool]
	RsyncPath      Value[string]
	RsyncVerbose   Value[bool] // being Set at all turns output on

	NFSVersion      Value[string]
	NFSUDP          Value[bool]
	NFSExport       Value[bool]
	NFSQuiet        Value[bool]
	MapUID          Value[string]
	MapGID          Value[string]
	LinuxNFSOptions Value[[]string]
	BSDNFSOptions   Value[[]string]

	SMBUsername Value[string]
	SMBPassword Value[string]
	SMBHost     Value[string]
	SMBID       Value[string]

	DockerConsistency Value[string]
	Ignore            Value[bool]

	// TypeOptions are "<type>__<option>" entries, which override the option
	// when that type is used. See ForType.
	TypeOptions []source.Entry
	// TypeFromBox says that the Vagrantfile of a box chose the type, which must
	// not open a directory outside the project (ADR-034).
	TypeFromBox bool
	// Plugin says that a plugin provides the type.
	Plugin bool
	// PluginOptions are the "<type>__<option>" entries for plugin types. See
	// PluginSettings.
	PluginOptions []PluginOption
}

// vgoOptions are the options vgo acts on itself whatever the type is, so that
// with a plugin's prefix they override vgo's and are not given to the plugin.
var vgoOptions = []string{"create", "disabled", "guestpath", "id"}

var folderFields = fields[SyncedFolder]{
	key("guestpath", func(f *SyncedFolder) *Value[string] { return &f.GuestPath }, readString),
	key("type", func(f *SyncedFolder) *Value[string] { return &f.Type }, readName),
	key("disabled", func(f *SyncedFolder) *Value[bool] { return &f.Disabled }, readBool),
	key("create", func(f *SyncedFolder) *Value[bool] { return &f.Create }, readBool),
	key("id", func(f *SyncedFolder) *Value[string] { return &f.ID }, readText),
	key("owner", func(f *SyncedFolder) *Value[string] { return &f.Owner }, readText),
	key("group", func(f *SyncedFolder) *Value[string] { return &f.Group }, readText),
	key("mount_options", func(f *SyncedFolder) *Value[[]string] { return &f.MountOptions }, readArray),
	key("hostpath_exact", func(f *SyncedFolder) *Value[bool] { return &f.HostPathExact }, readBool),
	key("automount", func(f *SyncedFolder) *Value[bool] { return &f.Automount }, readBool),
	key("SharedFoldersEnableSymlinksCreate", func(f *SyncedFolder) *Value[bool] { return &f.SymlinksCreate }, readBool),
	key("rsync__args", func(f *SyncedFolder) *Value[[]string] { return &f.RsyncArgs }, readArray),
	key("rsync__exclude", func(f *SyncedFolder) *Value[[]string] { return &f.RsyncExclude }, readStrings),
	key("rsync__auto", func(f *SyncedFolder) *Value[bool] { return &f.RsyncAuto }, readBool),
	key("rsync__chown", func(f *SyncedFolder) *Value[bool] { return &f.RsyncChown }, readBool),
	key("rsync__rsync_ownership", func(f *SyncedFolder) *Value[bool] { return &f.RsyncOwnership }, readBool),
	key("rsync__rsync_path", func(f *SyncedFolder) *Value[string] { return &f.RsyncPath }, readString),
	key("rsync__verbose", func(f *SyncedFolder) *Value[bool] { return &f.RsyncVerbose }, readBool),
	key("nfs_version", func(f *SyncedFolder) *Value[string] { return &f.NFSVersion }, readText),
	key("nfs_udp", func(f *SyncedFolder) *Value[bool] { return &f.NFSUDP }, readBool),
	key("nfs_export", func(f *SyncedFolder) *Value[bool] { return &f.NFSExport }, readBool),
	key("nfs__quiet", func(f *SyncedFolder) *Value[bool] { return &f.NFSQuiet }, readBool),
	key("map_uid", func(f *SyncedFolder) *Value[string] { return &f.MapUID }, readText),
	key("map_gid", func(f *SyncedFolder) *Value[string] { return &f.MapGID }, readText),
	key("linux__nfs_options", func(f *SyncedFolder) *Value[[]string] { return &f.LinuxNFSOptions }, readArray),
	key("bsd__nfs_options", func(f *SyncedFolder) *Value[[]string] { return &f.BSDNFSOptions }, readArray),
	key("smb_username", func(f *SyncedFolder) *Value[string] { return &f.SMBUsername }, readString),
	key("smb_password", func(f *SyncedFolder) *Value[string] { return &f.SMBPassword }, readString),
	key("smb_host", func(f *SyncedFolder) *Value[string] { return &f.SMBHost }, readString),
	key("smb_id", func(f *SyncedFolder) *Value[string] { return &f.SMBID }, readString),
	key("docker_consistency", func(f *SyncedFolder) *Value[string] { return &f.DockerConsistency }, readName),
	key("ignore", func(f *SyncedFolder) *Value[bool] { return &f.Ignore }, readBool),
}

// ForType returns the folder as the given type sees it.
func (f *SyncedFolder) ForType(kind string) SyncedFolder {
	out := *f
	for _, e := range f.TypeOptions {
		if option, ok := strings.CutPrefix(e.Key, kind+"__"); ok {
			if k, found := folderFields.find(option); found {
				// A bad value was already reported while decoding.
				_ = k.set(&out, e.Value, e.Pos)
			}
		}
	}
	return out
}

func (d *decoder) syncedFolder(vm *VM, c source.Call) {
	d.noBlock(c)
	d.maxArgs(c, 2)
	if d.fromBox {
		var ignored bool
		if c, ignored = d.boxFolder(c); ignored {
			return
		}
	}
	if len(c.Args) == 0 {
		d.errorf(c.Pos, "vm.synced_folder needs a host path")
		return
	}
	host, err := readString(c.Args[0])
	if err != nil {
		d.errorf(c.Pos, "vm.synced_folder host path: %v", err)
		return
	}
	if runtime.GOOS == "windows" {
		host = strings.ReplaceAll(host, `\`, "/")
	}
	f := &SyncedFolder{Pos: c.Pos, HostPath: set(host, c.Pos)}
	guest := ""
	if len(c.Args) > 1 && c.Args[1].Kind != source.Null {
		if guest, err = readString(c.Args[1]); err != nil {
			d.errorf(c.Pos, "vm.synced_folder guest path: %v", err)
		}
	}
	name, named := "", false
	var nfs *source.Entry
	for _, e := range c.Kwargs {
		switch e.Key {
		case "name":
			if name, err = readText(e.Value); err != nil {
				d.errorf(e.Pos, "synced_folder.name: %v", err)
			}
			named = true
		case "nfs":
			nfs = &e
		case "guestpath":
			if len(c.Args) < 2 {
				guest, err = readString(e.Value)
				if err != nil {
					d.errorf(e.Pos, "synced_folder.guestpath: %v", err)
				}
				continue
			}
			d.errorf(e.Pos, "synced_folder: the guest path is given twice")
		case "transient":
			d.errorf(e.Pos, "synced_folder.transient is not supported: Vagrant uses it internally")
		default:
			d.folderOption(f, e)
		}
	}
	if nfs != nil {
		on, err := readBool(nfs.Value)
		if err != nil {
			d.errorf(nfs.Pos, "synced_folder.nfs: %v", err)
		}
		if on {
			f.Type = set("nfs", nfs.Pos)
		}
	}
	f.TypeFromBox = d.fromBox && f.Type.State == Set
	if guest != "" {
		f.GuestPath = set(strings.TrimSuffix(guest, "/"), c.Pos)
	}
	if !named {
		name = guest
	}
	f.Name = name
	// Vagrant writes disabled on every call, so a later one enables again.
	if f.Disabled.State == Unset {
		f.Disabled = set(false, c.Pos)
	}
	vm.addSyncedFolder(f)
}

// boxFolder takes out of a box's synced folder what would be told to a plugin,
// which runs on this computer, and what opens this computer. A folder of a
// plugin type is ignored as a whole.
func (d *decoder) boxFolder(c source.Call) (source.Call, bool) {
	for _, e := range c.Kwargs {
		if e.Key != "type" {
			continue
		}
		// A bad value is reported later.
		if kind, err := readName(e.Value); err == nil && d.plugins.folder(kind) {
			d.warnf(c.Pos, "the %q synced folder of a box Vagrantfile is ignored, because a plugin acts on this computer", kind)
			return c, true
		}
	}
	c.Kwargs = slices.DeleteFunc(slices.Clone(c.Kwargs), func(e source.Entry) bool {
		_, _, ok := d.plugins.pluginOption(e.Key)
		if ok {
			d.warnf(e.Pos, "%q in a box Vagrantfile is ignored, because a plugin acts on this computer", e.Key)
		}
		if !ok && hostFolderOption(e.Key) {
			d.warnf(e.Pos, "synced_folder.%s in a box Vagrantfile is ignored, because it acts on this computer; "+
				"set it in your own Vagrantfile", e.Key)
			return true
		}
		return ok
	})
	return c, false
}

func (d *decoder) folderOption(f *SyncedFolder, e source.Entry) {
	if kind, option, ok := d.plugins.pluginOption(e.Key); ok {
		d.pluginFolderOption(f, kind, option, e)
		return
	}
	if _, ok := folderFields.find(e.Key); ok {
		assign(d, folderFields, f, "synced_folder", e.Key, e.Value, e.Pos)
		if e.Key == "bsd__nfs_options" && runtime.GOOS != "darwin" {
			d.warnf(e.Pos, "bsd__nfs_options only applies to macOS hosts")
		}
		if password, ok := f.SMBPassword.Get(); ok && e.Key == "smb_password" {
			d.sensitive = append(d.sensitive, password)
		}
		return
	}
	kind, option, scoped := strings.Cut(e.Key, "__")
	if scoped && slices.Contains(folderTypes, kind) {
		if _, ok := folderFields.find(option); ok {
			assign(d, folderFields, &SyncedFolder{}, "synced_folder", option, e.Value, e.Pos) // checks the type only
			f.TypeOptions = append(f.TypeOptions, e)
			if option == "smb_password" && e.Value.Kind == source.String {
				d.sensitive = append(d.sensitive, e.Value.Str)
			}
			return
		}
	}
	d.errorf(e.Pos, "unknown option %q for synced_folder; accepted: name, nfs, %s", e.Key, folderFields.names())
}

func (d *decoder) pluginFolderOption(f *SyncedFolder, kind, option string, e source.Entry) {
	if slices.Contains(vgoOptions, option) {
		assign(d, folderFields, &SyncedFolder{}, "synced_folder", option, e.Value, e.Pos) // checks the type only
		f.TypeOptions = append(f.TypeOptions, e)
		return
	}
	value, err := pluginValue(e.Value)
	if err != nil {
		d.errorf(e.Pos, "synced_folder.%s: %v", e.Key, err)
		return
	}
	f.PluginOptions = append(f.PluginOptions, PluginOption{Type: kind, Option: option, Value: value, Pos: e.Pos})
}

// addSyncedFolder merges option by option with an entry of the same name.
func (v *VM) addSyncedFolder(f *SyncedFolder) {
	for _, old := range v.SyncedFolders {
		if old.Name == f.Name {
			if f.Type.State != Unset {
				old.TypeFromBox = f.TypeFromBox
			}
			folderFields.merge(old, f)
			old.TypeOptions = append(slices.Clone(old.TypeOptions), f.TypeOptions...)
			old.PluginOptions = append(slices.Clone(old.PluginOptions), f.PluginOptions...)
			// The host path is not in the table: it is an argument, not an option.
			old.HostPath, old.Pos = f.HostPath, f.Pos
			return
		}
	}
	c := *f
	v.SyncedFolders = append(v.SyncedFolders, &c)
}

func (v *VM) mergeSyncedFolders(src []*SyncedFolder) {
	for _, f := range src {
		v.addSyncedFolder(f)
	}
}

func (v *VM) finalizeSyncedFolders(plugins PluginTypes) {
	shared := slices.ContainsFunc(v.SyncedFolders, func(f *SyncedFolder) bool {
		return f.HostPath.V == "." || f.Name == "/vagrant"
	})
	if !shared {
		none := source.Pos{}
		v.SyncedFolders = append(v.SyncedFolders, &SyncedFolder{
			Name: "/vagrant", HostPath: set(".", none), GuestPath: set("/vagrant", none),
			Disabled: set(false, none),
		})
	}
	for _, f := range v.SyncedFolders {
		if kind, ok := f.Type.Get(); ok {
			*f = f.ForType(kind)
		}
		boolDefault(&f.Disabled, false)
		boolDefault(&f.Create, false)
		boolDefault(&f.HostPathExact, false)
		fallback(&f.ID, f.Name)
		f.Plugin = plugins.folder(f.Type.V)
	}
}

// drivePattern matches a guest path such as "C:" or "shared:".
var drivePattern = regexp.MustCompile(`^\w+:`)

func (c *checker) syncedFolders(folders []*SyncedFolder) {
	used := map[string]bool{}
	for _, f := range folders {
		if f.Disabled.V {
			continue
		}
		switch guest := f.GuestPath.V; {
		case guest == "" && f.Name == "":
			c.errorf(f.Pos, "synced_folder needs a guest path or a name")
		case guest == "":
		case !strings.HasPrefix(guest, "/") && !drivePattern.MatchString(guest):
			c.errorf(f.Pos, "synced_folder guest path %q must be absolute", guest)
		case used[guest]:
			c.errorf(f.Pos, "synced_folder guest path %q is used more than once", guest)
		default:
			used[guest] = true
		}
		if host := f.HostPath.V; !f.Create.V && !c.isDir(host) {
			c.errorf(f.Pos, "synced_folder host path %q is not a directory; create it or set create to true", host)
		}
		kind := f.Type.V
		if kind != "" && !f.Plugin && !slices.Contains(folderTypes, kind) {
			c.errorf(f.Type.Pos, "unknown synced_folder type %q; accepted: %s", kind,
				accepted(folderTypes, c.env.plugins.SyncedFolders))
		}
		if kind == "nfs" {
			if !f.NFSQuiet.V && (f.Owner.State == Set || f.Group.State == Set) {
				c.errorf(f.Pos, "NFS synced folders do not support owner or group; remove them or set nfs__quiet")
			}
			if strings.HasPrefix(f.NFSVersion.V, "4") && f.NFSUDP.V {
				c.errorf(f.NFSUDP.Pos, "NFS version 4 does not work over UDP; set nfs_udp to false")
			}
		}
	}
}

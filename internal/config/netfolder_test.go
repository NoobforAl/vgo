package config

import (
	"slices"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
)

func TestNetworkFolderSettings(t *testing.T) {
	cfg := only(t, vbox(), project(box("a")))
	if n := cfg.NFS; !n.Functional.V || !n.VerifyInstalled.V || n.MapUID.V != AutoID || n.MapGID.V != AutoID || !cfg.SMB.Functional.V {
		t.Errorf("defaults: %+v, %+v", n, cfg.SMB)
	}
	cfg = only(t, vbox(), home(assignment("nfs.map_uid", num(7)), assignment("nfs.verify_installed", flag(false))),
		project(box("a"), assignment("nfs.map_uid", num(1000)), assignment("nfs.map_gid", source.Value{Kind: source.Null}),
			assignment("nfs.functional", flag(false)), assignment("smb.functional", flag(false))))
	n := cfg.NFS
	if n.Functional.V || n.VerifyInstalled.V || n.MapUID.V != "1000" || n.MapGID.State != Null || cfg.SMB.Functional.V {
		t.Errorf("written: %+v, %+v", n, cfg.SMB)
	}
}

// boxed resolves a project whose box says nodes.
func boxed(t *testing.T, nodes []source.Node, own ...source.Node) (*Environment, *SyncedFolder) {
	t.Helper()
	env := resolve(t, vbox(), Layer{Name: LayerBox, File: fileOf(nodes...)}, project(own...))
	folders := env.Machines[0].Config.VM.SyncedFolders
	i := slices.IndexFunc(folders, func(f *SyncedFolder) bool { return f.Name == "/a" })
	if i < 0 {
		return env, nil
	}
	return env, folders[i]
}

func TestBoxMayNotOpenTheHost(t *testing.T) {
	for _, name := range []string{
		"map_uid", "nfs__map_uid", "map_gid", "nfs_export", "linux__nfs_options", "nfs__linux__nfs_options",
		"bsd__nfs_options", "smb_username", "smb_password", "smb__smb_password", "smb_host", "smb_id", "rsync__type",
	} {
		// The value has no meaning: the option is taken out before it is read.
		env, f := boxed(t, []source.Node{folder(".", "/a", kw("type", str("rsync")), kw(name, str("nfs")))})
		if !contains(env.Warnings, source.Warning, "synced_folder."+name+" in a box Vagrantfile is ignored") {
			t.Errorf("%s: no warning in %v", name, env.Warnings)
		}
		if f == nil || f.Type.V != "rsync" || f.MapUID.State != Unset || f.SMBPassword.State != Unset ||
			f.SMBUsername.State != Unset || f.LinuxNFSOptions.State != Unset || f.SMBHost.State != Unset {
			t.Errorf("%s: the folder is %+v", name, f)
		}
	}

	env, _ := boxed(t, []source.Node{
		assignment("nfs.map_uid", num(0)), assignment("nfs.map_gid", num(0)),
		assignment("vm.allowed_synced_folder_types", list(sym("nfs"), sym("rsync"))),
	})
	cfg := env.Machines[0].Config
	if cfg.NFS.MapUID.V != AutoID || cfg.NFS.MapGID.V != AutoID || cfg.VM.AllowedSyncedFolderTypes.State != Unset {
		t.Errorf("the box set %+v, %+v", cfg.NFS, cfg.VM.AllowedSyncedFolderTypes)
	}
	if len(env.Warnings) != 3 {
		t.Errorf("warnings: %v", env.Warnings)
	}
}

func TestTypeFromBoxIsRemembered(t *testing.T) {
	nfs := func(host string) []source.Node { return []source.Node{folder(host, "/a", kw("nfs", flag(true)))} }
	for name, tt := range map[string]struct {
		own  []source.Node
		want bool
	}{
		"the box alone":                  {nil, true},
		"your path with the box's type":  {[]source.Node{folder("/etc", "/a")}, true},
		"your own type, whatever it was": {[]source.Node{folder("/etc", "/a", kw("type", sym("nfs")))}, false},
	} {
		_, f := boxed(t, nfs("."), tt.own...)
		if f == nil || f.Type.V != "nfs" || f.TypeFromBox != tt.want {
			t.Errorf("%s: %+v, want TypeFromBox %v", name, f, tt.want)
		}
	}
}

func TestScopedPasswordIsSensitive(t *testing.T) {
	env := resolve(t, vbox(), project(folder("a", "/a", kw("smb__smb_password", str("hush")))))
	if !slices.Contains(env.Sensitive(), "hush") {
		t.Errorf("sensitive = %q", env.Sensitive())
	}
}

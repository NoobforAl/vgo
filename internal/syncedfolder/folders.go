// Package syncedfolder shares directories of the host with a machine, with
// VirtualBox shared folders, with NFS, SMB or rsync, or with the types plugins
// provide.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package syncedfolder

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/pluginhost"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/state"
)

// The types of synced folders vgo has.
const (
	TypeVirtualBox = "virtualbox"
	TypeRsync      = "rsync"
	TypeNFS        = "nfs"
	TypeSMB        = "smb"
)

// virtualboxProvider is the only provider with folders of its own type.
const virtualboxProvider = "virtualbox"

// Options is what synced folders need.
type Options struct {
	Platform platform.Platform
	Runner   process.Runner
	// Plugins has the synced folder types of the installed plugins. Nil means
	// none. Such a type is used only when a folder names it.
	Plugins pluginhost.Folders
	// Home is needed for the types "nfs" and "smb".
	Home *state.Home
	// Scrubber learns the password the user types for "smb".
	Scrubber *secrets.Scrubber
}

type manager struct {
	Options
	rsync *Rsync
	// builtInOnly passes over the folders of plugin types, for those who only
	// look for the folders of one type of vgo's own.
	builtInOnly bool

	nfs       *nfsHost
	addresses func() ([]string, error) // of this computer

	mu     sync.Mutex
	logins map[string]*credentials // by the data directory of the machine
}

var (
	_ core.Folders       = (*manager)(nil)
	_ core.FolderCleaner = (*manager)(nil)
)

// New returns the synced folders of the types "virtualbox", which is the default
// with that provider, "rsync", "nfs", "smb" and those of o.Plugins.
func New(o Options) core.Folders { return newManager(o) }

func newManager(o Options) *manager {
	return &manager{Options: o, rsync: NewRsync(o), nfs: &nfsHost{o: o}, addresses: hostAddresses}
}

// folder is one synced folder with its type chosen.
type folder struct {
	set  config.SyncedFolder // as its type sees it
	kind string
	host string // absolute
}

func (f folder) guest() string { return f.set.GuestPath.V }

// label names a folder in a message.
func label(f *config.SyncedFolder) string {
	return fmt.Sprintf("%q", cmp.Or(f.Name, f.GuestPath.V, f.HostPath.V))
}

// resolve chooses the type of every enabled folder and refuses what vgo cannot
// carry out. It changes nothing.
func (s *manager) resolve(m core.MachineContext) ([]folder, error) {
	var out []folder
	for _, configured := range m.Config().VM.SyncedFolders {
		if configured.Disabled.V || configured.Plugin && s.builtInOnly {
			continue
		}
		kind, err := s.kind(m, configured)
		if err != nil {
			return nil, err
		}
		f := folder{set: configured.ForType(kind), kind: kind}
		if f.set.Disabled.V {
			continue
		}
		if f.host, err = s.hostPath(m.ProjectDir(), &f.set); err != nil {
			return nil, err
		}
		if err := checkFromBox(m.ProjectDir(), f); err != nil {
			return nil, err
		}
		if err := checkSettings(f, m.Config().UsesWinRM()); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, checkUnique(out)
}

// kind is the type of a folder: the one it names, or the first of the allowed
// ones that can be used.
func (s *manager) kind(m core.MachineContext, f *config.SyncedFolder) (string, error) {
	vm := &m.Config().VM
	vboxsf := m.ProviderName() == virtualboxProvider &&
		(vm.VirtualBox == nil || vm.VirtualBox.FunctionalVboxsf.Or(true))
	_, rsyncErr := s.Runner.LookPath("rsync")

	unsupported := func(kind string) error {
		return ErrUnsupported.With("folder", label(f)).With("what", fmt.Sprintf("the type %q", kind)).
			With("reason", "vgo has the types \"virtualbox\", \"nfs\", \"smb\" and \"rsync\".")
	}
	if kind := f.Type.V; kind != "" {
		if f.Plugin {
			if !slices.Contains(s.pluginTypes(), kind) {
				return "", ErrUnsupported.With("folder", label(f)).With("what", fmt.Sprintf("the type %q", kind)).
					With("reason", "No installed plugin provides it.")
			}
			return kind, nil
		}
		switch {
		case kind == TypeVirtualBox && vboxsf:
		case kind == TypeVirtualBox:
			return "", ErrUnusable.With("type", kind)
		case kind == TypeRsync && rsyncErr == nil:
		case kind == TypeRsync:
			return "", ErrRsyncNotFound.Wrap(rsyncErr)
		case kind == TypeNFS:
			return kind, s.nfsUsable(m)
		case kind == TypeSMB:
			return kind, s.smbUsable(m)
		default:
			return "", unsupported(kind)
		}
		return kind, nil
	}

	types := []string{TypeVirtualBox, TypeRsync}
	if allowed, ok := vm.AllowedSyncedFolderTypes.Get(); ok {
		types = allowed
	}
	other := ""
	var why error
	for _, kind := range types {
		switch kind = strings.TrimPrefix(kind, ":"); {
		case kind == TypeVirtualBox && vboxsf, kind == TypeRsync && rsyncErr == nil:
			return kind, nil
		case kind == TypeNFS || kind == TypeSMB:
			reason := s.nfsUsable(m)
			if kind == TypeSMB {
				reason = s.smbUsable(m)
			}
			if reason == nil {
				return kind, nil
			}
			if why == nil {
				why = reason
			}
		// A plugin type is never chosen by default.
		case kind != TypeVirtualBox && kind != TypeRsync && !slices.Contains(s.pluginTypes(), kind):
			other = kind
		}
	}
	if other != "" {
		return "", unsupported(other)
	}
	if why != nil {
		return "", why
	}
	return "", ErrNoDefaultType.With("folder", label(f)).With("types", strings.Join(types, ", "))
}

// hostPath makes the host path of a folder absolute.
func (o Options) hostPath(root string, f *config.SyncedFolder) (string, error) {
	path := f.HostPath.V
	if f.HostPathExact.V {
		if !filepath.IsAbs(path) {
			return "", ErrInvalid.With("folder", label(f)).
				With("reason", "with hostpath_exact the host path must be absolute")
		}
		return path, nil
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := o.Platform.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find the home directory: %w", err)
		}
		return filepath.Join(home, path[1:]), nil
	}
	switch {
	case filepath.IsAbs(path):
		return filepath.Clean(path), nil
	case strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`):
		return filepath.Join(filepath.VolumeName(root)+string(filepath.Separator), path), nil
	default:
		return filepath.Join(root, path), nil
	}
}

var shareNameSeparators = regexp.MustCompile(`[\s/\\]`)

// shareName is the name of a share, made from the ID of its folder as Vagrant
// makes it.
func shareName(id string) string {
	return strings.TrimPrefix(shareNameSeparators.ReplaceAllString(id, "_"), "_")
}

func (f folder) id() string { return cmp.Or(f.set.ID.V, f.set.Name, f.guest()) }

func hasControl(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) }

// checkFromBox keeps a box from opening a directory outside the project to the
// network, also through a link (ADR-034).
func checkFromBox(root string, f folder) error {
	if !f.set.TypeFromBox || f.kind != TypeNFS && f.kind != TypeSMB {
		return nil
	}
	inside, err := filepath.Rel(realPath(root), realPath(f.host))
	if err == nil && filepath.IsLocal(inside) {
		return nil
	}
	return ErrFromBox.With("folder", label(&f.set)).With("type", f.kind).With("path", f.host)
}

// realPath is a path with its links followed, as far as it exists.
func realPath(path string) string {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		return target
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(realPath(parent), filepath.Base(path))
}

// drivePath is a path of a Windows guest that names its drive.
var drivePath = regexp.MustCompile(`^[A-Za-z]:[/\\]`)

// checkSettings refuses what the type of the folder would ignore, and values
// that must not reach a command line. windows says that the guest is Windows.
func checkSettings(f folder, windows bool) error {
	s := &f.set
	invalid := func(reason string) error {
		return ErrInvalid.With("folder", label(s)).With("reason", reason)
	}
	unsupported := func(what, reason string) error {
		return ErrUnsupported.With("folder", label(s)).With("what", what).With("reason", reason)
	}
	if slices.ContainsFunc([]string{f.host, f.guest(), s.Owner.V, s.Group.V}, hasControl) {
		return invalid("its paths, owner and group must not hold control characters")
	}
	for _, value := range []string{s.Owner.V, s.Group.V} {
		if strings.HasPrefix(value, "-") || strings.Contains(value, ":") {
			return invalid("an owner or group must not start with \"-\" or hold \":\"")
		}
	}
	if s.Plugin {
		return checkPlugin(f)
	}
	switch f.kind {
	case TypeVirtualBox:
		if s.Automount.V {
			return unsupported("automount", "Leave it out; vgo mounts the folder itself.")
		}
		if name := shareName(f.id()); name == "" || strings.HasPrefix(name, "-") || hasControl(name) {
			return invalid("its name or id gives no usable VirtualBox share name")
		}
		guest := f.guest()
		if windows {
			// Windows takes neither an owner nor a mode, and Vagrant ignores
			// them there.
			if s.Owner.V != "" || s.Group.V != "" || len(s.MountOptions.V) > 0 {
				return unsupported("owner, group and mount_options in a Windows guest", "Leave them out.")
			}
			if guest != "" && !strings.HasPrefix(guest, "/") && !drivePath.MatchString(guest) {
				return invalid("the guest path must start with \"/\" or a drive such as \"C:/\"")
			}
			return nil
		}
		if guest != "" && !strings.HasPrefix(guest, "/") {
			return invalid("the guest path must start with \"/\"")
		}
	case TypeNFS, TypeSMB:
		if windows {
			return unsupported(fmt.Sprintf("the type %q in a Windows guest", f.kind), "Use the type \"virtualbox\".")
		}
		if s.Automount.V {
			return unsupported(fmt.Sprintf("automount with the type %q", f.kind), "Leave it out; vgo mounts the folder itself.")
		}
		if !strings.HasPrefix(f.guest(), "/") {
			return invalid(fmt.Sprintf("the type %q needs a guest path that starts with \"/\"", f.kind))
		}
		if f.kind == TypeNFS {
			return checkNFS(f)
		}
		return checkSMB(f)
	case TypeRsync:
		if windows {
			return unsupported("the type \"rsync\" in a Windows guest",
				"vgo runs rsync over SSH only; use the type \"virtualbox\", or a file provisioner.")
		}
		if len(s.MountOptions.V) > 0 {
			return unsupported("mount_options with the type \"rsync\"", "rsync mounts nothing.")
		}
		if s.Automount.V {
			return unsupported("automount with the type \"rsync\"", "rsync mounts nothing.")
		}
		if guest := f.guest(); !strings.HasPrefix(guest, "/") {
			return invalid("the type \"rsync\" needs a guest path that starts with \"/\"")
		} else if strings.ContainsAny(guest, "*?[") {
			return invalid("an rsync guest path must not hold \"*\", \"?\" or \"[\"")
		}
	}
	return nil
}

func checkUnique(folders []folder) error {
	shares := map[string]bool{}
	for _, f := range folders {
		if f.kind != TypeVirtualBox {
			continue
		}
		name := strings.ToLower(shareName(f.id()))
		if shares[name] {
			return ErrInvalid.With("folder", label(&f.set)).
				With("reason", fmt.Sprintf("another folder has the VirtualBox share name %q too; set another id", shareName(f.id())))
		}
		shares[name] = true
	}
	return nil
}

// checkHost reports a host path that is not a directory and will not be made
// one.
func checkHost(f folder) error {
	info, err := os.Stat(f.host)
	switch {
	case errors.Is(err, fs.ErrNotExist) && f.set.Create.V:
		return nil
	case err != nil:
		return ErrHostPath.With("path", f.host).Wrap(err)
	case !info.IsDir():
		return ErrHostPath.With("path", f.host)
	}
	return nil
}

// Check reports what cannot be done. It changes nothing.
func (s *manager) Check(m core.MachineContext) error {
	folders, err := s.resolve(m)
	if err != nil {
		return err
	}
	for _, f := range folders {
		if err := checkHost(f); err != nil {
			return err
		}
	}
	if err := s.checkNFSFolders(m, folders); err != nil {
		return err
	}
	return s.checkSMBFolders(m, folders)
}

// Cleanup takes the exports and shares of the machine away.
func (s *manager) Cleanup(ctx context.Context, m core.MachineContext) error {
	return errors.Join(s.closeNFS(ctx, m), s.unshare(ctx, m))
}

// ready resolves the folders and follows the links of their host paths.
func (s *manager) ready(m core.MachineContext, create bool) ([]folder, error) {
	folders, err := s.resolve(m)
	if err != nil {
		return nil, err
	}
	for i, f := range folders {
		// A plugin is given a folder that is there, also when the machine was
		// not prepared.
		if (create || f.set.Plugin) && f.set.Create.V {
			// The guest gets the whole directory, so others on the host keep
			// only what the umask gives them.
			if err := os.MkdirAll(f.host, 0o755); err != nil { // #nosec G301 -- a project directory, not a secret
				return nil, ErrCreate.With("path", f.host).Wrap(err)
			}
		}
		if err := checkHost(f); err != nil {
			return nil, err
		}
		if f.set.HostPathExact.V {
			continue
		}
		// Some Windows drives cannot be resolved; their path is good as it is.
		if followed, err := filepath.EvalSymlinks(f.host); err == nil {
			folders[i].host = followed
		}
	}
	return folders, nil
}

// Prepare makes the missing host directories, shares the "virtualbox" and "smb"
// folders and remembers the "rsync" ones. The machine is off.
func (s *manager) Prepare(ctx context.Context, m core.MachineContext, host core.SharedFolderHost) error {
	folders, err := s.ready(m, true)
	if err != nil {
		return err
	}
	var shares []core.Share
	var synced []RsyncFolder
	for _, f := range folders {
		switch f.kind {
		case TypeVirtualBox:
			symlinks := !s.Platform.IsSet("VAGRANT_DISABLE_VBOXSYMLINKCREATE")
			symlinks = f.set.SymlinksCreate.Or(symlinks)
			shares = append(shares, core.Share{Name: shareName(f.id()), HostPath: f.host, SymlinksCreate: symlinks})
		case TypeRsync:
			synced = append(synced, rsyncFolder(f))
		}
	}
	switch {
	case host != nil:
		// Also when there are none: shares of an earlier boot are removed.
		if err := host.SetShares(ctx, shares); err != nil {
			return err //nolint:wrapcheck // the provider says what failed
		}
	case len(shares) > 0:
		return ErrUnusable.With("type", TypeVirtualBox)
	}
	if len(exported(folders)) == 0 {
		// The machine works without; "destroy" is stricter.
		if err := s.closeNFS(ctx, m); err != nil {
			m.UI().Warn("NFS exports the machine no longer uses are still there: " + err.Error())
		}
	}
	if err := s.share(ctx, m, folders); err != nil {
		return err
	}
	return remember(m, synced)
}

// Enable mounts the shared folders, copies the rsync ones and then has the
// plugins set up theirs.
func (s *manager) Enable(ctx context.Context, t core.FolderTarget) error {
	folders, err := s.ready(t.Machine, false)
	if err != nil {
		return err
	}
	// A shorter guest path first, so that a mount does not hide one made
	// before it.
	slices.SortStableFunc(folders, func(a, b folder) int { return cmp.Compare(len(a.guest()), len(b.guest())) })
	if err := s.mount(ctx, t, folders); err != nil {
		return err
	}
	for _, f := range folders {
		if f.kind != TypeRsync {
			continue
		}
		if err := s.rsync.Sync(ctx, t, rsyncFolder(f)); err != nil {
			return err
		}
	}
	return s.enablePlugins(ctx, t, folders)
}

// mount mounts the folders of the types "virtualbox", "nfs" and "smb", in the
// order given.
func (s *manager) mount(ctx context.Context, t core.FolderTarget, folders []folder) error {
	boxed, nfs, smb := ofKind(folders, TypeVirtualBox), ofKind(folders, TypeNFS), ofKind(folders, TypeSMB)
	ui := t.Machine.UI()

	mounter, ok := t.Guest.(core.SharedFolderMounter)
	if !ok && slices.ContainsFunc(boxed, func(f folder) bool { return f.guest() != "" }) {
		return ErrGuest.With("guest", t.Guest.Name()).With("what", "mounting VirtualBox shared folders")
	}
	nfsMounter, ok := t.Guest.(core.NFSMounter)
	if !ok && len(nfs) > 0 {
		return ErrGuest.With("guest", t.Guest.Name()).With("what", "mounting NFS shared folders")
	}
	nfsHost := ""
	if len(nfs) > 0 {
		if t.Machine.Config().NFS.VerifyInstalled.V {
			if err := nfsMounter.InstallNFS(ctx, t.Communicator); err != nil {
				return err //nolint:wrapcheck // the guest says what failed
			}
		}
		var err error
		if nfsHost, err = s.openNFS(ctx, t, nfs); err != nil {
			return err
		}
	}
	var target *smbTarget
	if len(smb) > 0 {
		var err error
		if target, err = s.openSMB(ctx, t, smb); err != nil {
			return err
		}
	}
	if len(boxed)+len(nfs)+len(smb) > 0 {
		ui.Output("Mounting shared folders...")
	}
	for _, f := range folders {
		if f.kind == TypeVirtualBox && f.guest() == "" {
			ui.Detail("Automounting disabled: " + f.host)
			continue
		}
		var err error
		switch f.kind {
		case TypeVirtualBox:
			ui.Detail(f.host + " => " + f.guest())
			err = mounter.MountSharedFolder(ctx, t.Communicator, core.SharedMount{
				Name: shareName(f.id()), GuestPath: f.guest(),
				Owner: f.set.Owner.V, Group: f.set.Group.V, Options: slices.Clone(f.set.MountOptions.V),
			})
		case TypeNFS:
			ui.Detail(f.host + " => " + f.guest() + " (NFS)")
			err = mountNFS(ctx, t, nfsMounter, nfsHost, f)
		case TypeSMB:
			ui.Detail(f.host + " => " + f.guest() + " (SMB)")
			err = s.mountSMB(ctx, t, target, f)
		}
		if err != nil {
			return err //nolint:wrapcheck // the guest says what failed
		}
	}
	return nil
}

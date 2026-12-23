// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package syncedfolder

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

// nfsRecord is the file of a machine's data that says vgo exported something for
// it.
const nfsRecord = "nfs_exports"

// nfsProvider returns the provider of the machine, if it can have NFS folders.
func nfsProvider(m core.MachineContext) (core.NFSProvider, bool) {
	owner, ok := m.(interface{ Provider() core.Provider })
	if !ok {
		return nil, false
	}
	p, ok := owner.Provider().(core.NFSProvider)
	return p, ok
}

// nfsUsable says why the machine cannot have folders of the type "nfs", or nil.
func (s *manager) nfsUsable(m core.MachineContext) error {
	if !m.Config().NFS.Functional.V {
		return ErrNFSNotSupported.With("reason", "config.nfs.functional is false.")
	}
	if err := s.nfs.usable(); err != nil {
		return err
	}
	if _, ok := nfsProvider(m); !ok {
		return ErrNFSNotSupported.With("reason",
			fmt.Sprintf("the provider %q does not tell the addresses NFS needs.", m.ProviderName()))
	}
	return nil
}

var nfsVersion = regexp.MustCompile(`^[34](\.[0-2])?$`)

// checkNFS refuses the settings of an NFS folder that cannot be carried out.
func checkNFS(f folder) error {
	s := &f.set
	invalid := func(reason string) error {
		return ErrInvalid.With("folder", label(s)).With("reason", reason)
	}
	if version, ok := s.NFSVersion.Get(); ok && !nfsVersion.MatchString(version) {
		return invalid(fmt.Sprintf("the NFS version %q is not 3, 4, 4.0, 4.1 or 4.2", version))
	}
	for _, id := range []config.Value[string]{s.MapUID, s.MapGID} {
		if v, ok := id.Get(); ok && !mappable(v) {
			return invalid(fmt.Sprintf("map_uid and map_gid must be a number, \"auto\" or nil, and not %q", v))
		}
	}
	for _, options := range [][]string{s.LinuxNFSOptions.V, s.BSDNFSOptions.V} {
		if _, err := exportOptions(label(s), options); err != nil {
			return err
		}
	}
	return nil
}

func mappable(id string) bool {
	_, err := strconv.ParseUint(id, 10, 32)
	return err == nil || id == config.AutoID
}

// ofKind returns the folders of one type.
func ofKind(folders []folder, kind string) []folder {
	return slices.DeleteFunc(slices.Clone(folders), func(f folder) bool { return f.kind != kind })
}

// exported are the folders vgo has to export itself (nfs_export).
func exported(folders []folder) []folder {
	return slices.DeleteFunc(ofKind(folders, TypeNFS), func(f folder) bool { return !f.set.NFSExport.Or(true) })
}

// mapping returns the numbers of the user and group that the files of the
// machine get on this computer. "" is for none.
func (s *manager) mapping(f folder, set *config.NFS) (uid, gid string, err error) {
	choose := func(own, general config.Value[string]) string {
		switch own.State {
		case config.Set:
			return own.V
		case config.Null:
			return ""
		}
		return general.V
	}
	uid, gid = choose(f.set.MapUID, set.MapUID), choose(f.set.MapGID, set.MapGID)
	for _, id := range []string{uid, gid} {
		if id != "" && !mappable(id) {
			return "", "", ErrInvalid.With("folder", label(&f.set)).
				With("reason", fmt.Sprintf("config.nfs.map_uid and map_gid must be a number, \"auto\" or nil, and not %q", id))
		}
	}
	if uid != config.AutoID && gid != config.AutoID {
		return uid, gid, nil
	}
	owner, group, err := s.Platform.Owner(f.host)
	if err != nil {
		return "", "", err //nolint:wrapcheck // names the directory
	}
	if uid == config.AutoID {
		admin, err := s.Platform.IsAdmin()
		if err != nil {
			return "", "", fmt.Errorf("find out whether vgo runs as root: %w", err)
		}
		if owner == 0 && !admin {
			return "", "", ErrInvalid.With("folder", label(&f.set)).
				With("reason", "the directory belongs to root, so the machine would get the rights of root in it. "+
					"Set map_uid to the user whose rights it is to have")
		}
		uid = strconv.FormatUint(uint64(owner), 10)
	}
	if gid == config.AutoID {
		gid = strconv.FormatUint(uint64(group), 10)
	}
	return uid, gid, nil
}

// nfsExports are the directories to open for a machine.
func (s *manager) nfsExports(m core.MachineContext, folders []folder) ([]nfsExport, error) {
	var out []nfsExport
	for _, f := range exported(folders) {
		uid, gid, err := s.mapping(f, &m.Config().NFS)
		if err != nil {
			return nil, err
		}
		compile, written := linuxOptions, f.set.LinuxNFSOptions
		if s.Platform.OS == darwin {
			compile = func(folder, _ string, written []string, uid, gid string) ([]string, error) {
				return darwinOptions(folder, written, uid, gid)
			}
			written = f.set.BSDNFSOptions
		}
		// An empty list that was written is not the default.
		list := written.V
		if written.State == config.Set && list == nil {
			list = []string{}
		}
		options, err := compile(label(&f.set), f.host, list, uid, gid)
		if err != nil {
			return nil, err
		}
		out = append(out, nfsExport{folder: label(&f.set), path: f.host, options: options})
	}
	return uniqueExports(out)
}

// checkNFSFolders reports before anything is made what keeps the NFS folders
// from working.
func (s *manager) checkNFSFolders(m core.MachineContext, folders []folder) error {
	folders = ofKind(folders, TypeNFS)
	if len(folders) == 0 {
		return nil
	}
	p, ok := nfsProvider(m)
	if !ok {
		return s.nfsUsable(m)
	}
	if err := p.CheckNFS(); err != nil {
		return err //nolint:wrapcheck // the provider says what is missing
	}
	// A directory that is not there yet has no owner.
	folders = slices.DeleteFunc(folders, func(f folder) bool { return !exists(f.host) })
	exports, err := s.nfsExports(m, folders)
	if err != nil {
		return err
	}
	if s.Platform.OS == darwin {
		_, err = darwinLines(exports, nil)
	}
	return err
}

// tag names something of vgo's in a place it shares with others.
func tag(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		// Never fails, and the length keeps two lists from being the same.
		_, _ = fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func (o Options) homeDir() string {
	if o.Home == nil {
		return ""
	}
	return o.Home.Dir()
}

func (s *manager) blockKey(m core.MachineContext) (blockKey, error) {
	if !plainID.MatchString(m.ID()) {
		return blockKey{}, fmt.Errorf("export the NFS folders of machine %q: %q is not an ID", m.Name(), m.ID())
	}
	return blockKey{uid: strconv.Itoa(max(os.Getuid(), 0)), home: tag(s.homeDir()), machine: m.ID()}, nil
}

// staleBlocks tells the blocks this user and state directory of vgo left behind
// for machines that are gone. When that cannot be known of every machine, none
// is stale.
func (s *manager) staleBlocks(own blockKey) func(blockKey) bool {
	never := func(blockKey) bool { return false }
	if s.Home == nil {
		return never
	}
	entries, err := s.Home.Index().List()
	if err != nil {
		return never
	}
	alive := map[string]bool{own.machine: true}
	for _, e := range entries {
		id, err := e.MachineID()
		if err != nil {
			return never
		}
		alive[id] = true
	}
	return func(k blockKey) bool { return k.uid == own.uid && k.home == own.home && !alive[k.machine] }
}

// openNFS exports the folders of the running machine and returns the address of
// this computer.
func (s *manager) openNFS(ctx context.Context, t core.FolderTarget, folders []folder) (string, error) {
	m := t.Machine
	p, ok := nfsProvider(m)
	if !ok {
		return "", s.nfsUsable(m)
	}
	found, err := p.NFSAddresses(ctx)
	if err != nil {
		return "", err //nolint:wrapcheck // the provider says what is missing
	}
	host, err := netip.ParseAddr(found.Host)
	if err != nil {
		return "", ErrNFSAddress.With("reason", fmt.Sprintf("%q is not an address of this computer", found.Host))
	}
	var clients []netip.Addr
	for _, text := range found.Machine {
		a, parseErr := netip.ParseAddr(text)
		if parseErr != nil || a.Zone() != "" || a.IsUnspecified() {
			return "", ErrNFSAddress.With("reason", fmt.Sprintf("%q is not an address of the machine", text))
		}
		if !slices.Contains(clients, a) {
			clients = append(clients, a)
		}
	}
	if len(clients) == 0 {
		return "", ErrNFSAddress.With("reason", "the machine has none")
	}
	exports, err := s.nfsExports(m, folders)
	if err != nil || len(exports) == 0 {
		return host.String(), err
	}
	lines := linuxLines(exports, clients)
	if s.Platform.OS == darwin {
		if lines, err = darwinLines(exports, clients); err != nil {
			return "", err
		}
	}
	key, err := s.blockKey(m)
	if err != nil {
		return "", err
	}
	m.UI().Info("Exporting NFS shared folders...")
	// Written first: what is half done has to be found again.
	if err := m.Data().WriteFile(nfsRecord, []byte(key.String())); err != nil {
		return "", err //nolint:wrapcheck // already names the file
	}
	return host.String(), s.nfs.export(ctx, m.UI(), key, lines, exports, clients, s.staleBlocks(key))
}

// closeNFS takes the exports of a machine away, and those of machines that are
// gone.
func (s *manager) closeNFS(ctx context.Context, m core.MachineContext) error {
	if s.Platform.OS != linux && s.Platform.OS != darwin || m.ID() == "" {
		return nil
	}
	_, err := m.Data().ReadFile(nfsRecord)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck // already names the machine
	}
	key, err := s.blockKey(m)
	if err != nil {
		return err
	}
	stale := s.staleBlocks(key)
	if err := s.nfs.remove(ctx, m.UI(), func(k blockKey) bool { return k == key || stale(k) }); err != nil {
		return err
	}
	return m.Data().RemoveFile(nfsRecord) //nolint:wrapcheck // already names the file
}

// mountNFS mounts one folder in the guest.
func mountNFS(ctx context.Context, t core.FolderTarget, mounter core.NFSMounter, host string, f folder) error {
	options := []string{"vers=" + cmp.Or(f.set.NFSVersion.V, "3")}
	if f.set.NFSUDP.V {
		options = append(options, "udp")
	}
	return mounter.MountNFS(ctx, t.Communicator, core.NFSMount{ //nolint:wrapcheck // the guest says what failed
		Host: host, HostPath: f.host, GuestPath: f.guest(), Options: append(options, f.set.MountOptions.V...),
	})
}

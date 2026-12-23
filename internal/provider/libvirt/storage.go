package libvirt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

const (
	// lockName guards the shared volumes and the networks of this home.
	lockName = "libvirt"
	// stateDir of the home holds its ID and what is known of its box volumes.
	stateDir = "libvirt"
	homeFile = "home-id"

	// What the file of a box volume says. The file is written before the volume
	// is made, so that one whose copy was cut short is known.
	volumeCopying = "copying"
	volumeReady   = "ready"
)

// poolTypes are the pools whose volumes are files, which qcow2 disks need.
var poolTypes = []string{"dir", "fs", "netfs"}

// locked runs work while no other run of vgo with this home changes its networks
// or box volumes. home identifies the home in the marks of what it made.
func (b *backend) locked(ctx context.Context, work func(home string) error) (err error) {
	wait, cancel := interruptible(ctx)
	defer cancel()
	lock, err := b.Home.Lock(wait, lockName)
	if err != nil {
		return orInterrupted(ctx, fmt.Errorf("lock the libvirt data of vgo: %w", err))
	}
	defer func() { err = errors.Join(err, lock.Unlock()) }()
	home, err := b.homeID()
	if err != nil {
		return err
	}
	return work(home)
}

// homeID returns the ID of this home, made on its first use.
func (b *backend) homeID() (string, error) {
	dir, err := b.Home.Ensure(stateDir)
	if err != nil {
		return "", fmt.Errorf("prepare the libvirt data of vgo: %w", err)
	}
	path := filepath.Join(dir, homeFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		id := b.host.uuid()
		if err = os.WriteFile(path, []byte(id), 0o600); err != nil {
			return "", fmt.Errorf("write the ID of the home: %w", err)
		}
		return id, nil
	}
	if err != nil {
		return "", fmt.Errorf("read the ID of the home: %w", err)
	}
	id := strings.TrimSpace(string(data))
	if !uuidPattern.MatchString(id) {
		return "", fmt.Errorf("the ID in %s is damaged", path)
	}
	return id, nil
}

// pool returns a storage pool vgo can use.
func (v virsh) pool(ctx context.Context, name string) (pool, error) {
	unusable := func(reason string) (pool, error) {
		return pool{}, ErrPool.With("pool", name).With("uri", v.uri).With("reason", reason)
	}
	listed := func(options ...string) (bool, error) {
		names, err := v.lines(ctx, append([]string{"pool-list", "--name"}, options...)...)
		return slices.ContainsFunc(names, func(n string) bool { return strings.TrimSpace(n) == name }), err
	}
	there, err := listed("--all")
	if err != nil {
		return pool{}, fmt.Errorf("list the storage pools: %w", err)
	}
	if !there {
		return unusable("there is none of that name")
	}
	active, err := listed()
	if err != nil {
		return pool{}, fmt.Errorf("list the storage pools: %w", err)
	}
	if !active {
		return unusable("it is not active")
	}
	var out pool
	if err := v.read(ctx, &out, "pool-dumpxml", arg("pool", name)); err != nil {
		return pool{}, fmt.Errorf("read the storage pool: %w", err)
	}
	if !slices.Contains(poolTypes, out.Type) {
		return unusable("it is of the type " + out.Type + ", and vgo needs one that keeps files (" + strings.Join(poolTypes, ", ") + ")")
	}
	return out, nil
}

// volumes returns the names of the volumes of a pool. A name with several spaces
// in a row, which vgo never makes, may come out short.
func (v virsh) volumes(ctx context.Context, pool string) ([]string, error) {
	lines, err := v.lines(ctx, "vol-list", arg("pool", pool))
	if err != nil {
		return nil, fmt.Errorf("list the volumes of the storage pool: %w", err)
	}
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if at := strings.Index(line, "  "); at >= 0 {
			line = line[:at]
		}
		lines[i] = line
	}
	return lines, nil
}

func (v virsh) volume(ctx context.Context, pool, name string) (volume, error) {
	var out volume
	if err := v.read(ctx, &out, "vol-dumpxml", arg("vol", name), arg("pool", pool)); err != nil {
		return out, fmt.Errorf("read the volume %q: %w", name, err)
	}
	return out, nil
}

func (v virsh) deleteVolume(ctx context.Context, pool, name string) error {
	if _, err := v.run(ctx, nil, "vol-delete", arg("vol", name), arg("pool", pool)); err != nil {
		return fmt.Errorf("remove the volume %q: %w", name, err)
	}
	return nil
}

// boxVolumeName names the copy of a disk of a box in a pool. Another file gives
// another name, so a box that was added again is copied again.
func boxVolumeName(home string, v virsh, pool string, i image) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%d\x00%d\x00%d",
		v.uri, pool, i.path, i.size, i.capacity, i.changed.UnixNano()))
	return "vgo-box-" + home[:8] + "-" + hex.EncodeToString(sum[:12]) + ".qcow2"
}

func (b *backend) volumeFile(name string) string {
	return filepath.Join(b.Home.Dir(), stateDir, name)
}

// boxVolume makes sure the disk of a box is in the pool and returns its volume.
// The machines share it and never write to it. The caller holds the lock.
func (p *provider) boxVolume(ctx context.Context, v virsh, pool, name string, i image) (volume, error) {
	names, err := v.volumes(ctx, pool)
	if err != nil {
		return volume{}, err
	}
	there := slices.Contains(names, name)
	known, err := os.ReadFile(p.volumeFile(name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return volume{}, fmt.Errorf("read what is known of the box volume: %w", err)
	}
	if there {
		switch string(known) {
		case volumeReady:
			found, err := v.volume(ctx, pool, name)
			if err != nil {
				return volume{}, err
			}
			if found.Target.Format.Type != "qcow2" || found.Capacity.Value != i.capacity || found.Backing != nil {
				return volume{}, ErrNotOurs.With("what", "volume").With("name", name)
			}
			return found, nil
		case volumeCopying:
			if err := v.deleteVolume(ctx, pool, name); err != nil {
				return volume{}, err
			}
		default:
			return volume{}, ErrNotOurs.With("what", "volume").With("name", name)
		}
	}

	p.m.UI().Detail(fmt.Sprintf("Copying the disk of the box into the storage pool '%s' (%s)...", pool, size(i.size)))
	if err := os.WriteFile(p.volumeFile(name), []byte(volumeCopying), 0o600); err != nil {
		return volume{}, fmt.Errorf("remember the box volume: %w", err)
	}
	made := volume{Name: name, Capacity: quantity{Unit: "bytes", Value: i.capacity}}
	made.Target.Format.Type = "qcow2"
	made.Target.Permissions = &permissions{Mode: "0444"}
	if err := v.define(ctx, made, "vol-create", arg("pool", pool)); err != nil {
		return volume{}, fmt.Errorf("make the box volume: %w", err)
	}
	if _, err := v.run(ctx, nil, "vol-upload", arg("vol", name), arg("file", i.path), arg("pool", pool)); err != nil {
		return volume{}, fmt.Errorf("copy the disk of the box: %w", err)
	}
	if err := os.WriteFile(p.volumeFile(name), []byte(volumeReady), 0o600); err != nil {
		return volume{}, fmt.Errorf("remember the box volume: %w", err)
	}
	return v.volume(ctx, pool, name)
}

// diskPrefix starts the names of the volumes of a machine. The UUID is random,
// so nothing else has it.
func diskPrefix(uuid string) string { return "vgo-" + uuid + "-" }

// makeDisk makes a disk of a machine on top of a box volume.
func (v virsh) makeDisk(ctx context.Context, pool, uuid string, index int, base volume) error {
	made := volume{
		Name: fmt.Sprintf("%s%d.qcow2", diskPrefix(uuid), index), Capacity: base.Capacity,
		Backing: &volumeBacking{Path: base.Target.Path, Format: model{Type: "qcow2"}},
	}
	made.Target.Format.Type = "qcow2"
	if err := v.define(ctx, made, "vol-create", arg("pool", pool)); err != nil {
		return fmt.Errorf("make the disk of the machine: %w", err)
	}
	return nil
}

// disks returns the paths of the disks of a machine, in their order.
func (v virsh) disks(ctx context.Context, rec record) ([]string, error) {
	names, err := v.volumes(ctx, rec.Pool)
	if err != nil {
		return nil, err
	}
	var out []string
	for i := range maxDisks {
		name := fmt.Sprintf("%s%d.qcow2", diskPrefix(rec.UUID), i)
		if !slices.Contains(names, name) {
			break
		}
		found, err := v.volume(ctx, rec.Pool, name)
		if err != nil {
			return nil, err
		}
		out = append(out, found.Target.Path)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the disks of the machine are not in the storage pool %q", rec.Pool)
	}
	return out, nil
}

// deleteDisks removes the volumes of a machine.
func (v virsh) deleteDisks(ctx context.Context, rec record) error {
	names, err := v.volumes(ctx, rec.Pool)
	if err != nil {
		return err
	}
	for _, name := range names {
		if strings.HasPrefix(name, diskPrefix(rec.UUID)) {
			if err := v.deleteVolume(ctx, rec.Pool, name); err != nil {
				return err
			}
		}
	}
	return nil
}

// dropBoxVolumes removes the shared volumes of a machine that is about to go,
// unless something still uses them. Whatever cannot be found out keeps a volume.
// The caller holds the lock.
func (p *provider) dropBoxVolumes(ctx context.Context, v virsh, rec record) error {
	var candidates []volume
	names, err := v.volumes(ctx, rec.Pool)
	if err != nil {
		return err
	}
	for _, name := range rec.Boxes {
		// The home that made a volume has a file about it.
		if _, statErr := os.Stat(p.volumeFile(name)); statErr != nil || !strings.HasPrefix(name, "vgo-box-") {
			continue
		}
		if !slices.Contains(names, name) {
			if err = os.Remove(p.volumeFile(name)); err != nil {
				return fmt.Errorf("forget a box volume: %w", err)
			}
			continue
		}
		found, volumeErr := v.volume(ctx, rec.Pool, name)
		if volumeErr != nil {
			return volumeErr
		}
		candidates = append(candidates, found)
	}
	if len(candidates) == 0 {
		return nil
	}
	views, err := v.views(ctx, rec.UUID)
	if err != nil {
		return err
	}
	based, err := v.bases(ctx)
	if err != nil {
		return err
	}
	for _, c := range candidates {
		path := c.Target.Path
		if based[path] || slices.ContainsFunc(views, func(d domainView) bool { return d.opens(path) }) {
			continue
		}
		if err := v.deleteVolume(ctx, rec.Pool, c.Name); err != nil {
			return err
		}
		if err := os.Remove(p.volumeFile(c.Name)); err != nil {
			return fmt.Errorf("forget a box volume: %w", err)
		}
	}
	return nil
}

// bases returns the files that volumes of the active pools are based on.
func (v virsh) bases(ctx context.Context) (map[string]bool, error) {
	pools, err := v.lines(ctx, "pool-list", "--name")
	if err != nil {
		return nil, fmt.Errorf("list the storage pools: %w", err)
	}
	out := map[string]bool{}
	for _, name := range pools {
		name = strings.TrimSpace(name)
		// What was made without libvirt is not known before this.
		if _, err := v.run(ctx, nil, "pool-refresh", arg("pool", name)); err != nil {
			return nil, fmt.Errorf("look into the storage pool %q: %w", name, err)
		}
		volumes, err := v.volumes(ctx, name)
		if err != nil {
			return nil, err
		}
		for _, one := range volumes {
			found, err := v.volume(ctx, name, one)
			if err != nil {
				return nil, err
			}
			if found.Backing != nil {
				out[found.Backing.Path] = true
			}
		}
	}
	return out, nil
}

// checkDiskSpace compares what the disks of the box can grow to with what is
// free in the storage pool (ADR-028).
func (p *provider) checkDiskSpace() action.Step {
	return step("check_disk_space", func(ctx context.Context, r *action.Run, s *session) error {
		s.phase("Checking disk space")
		l := s.m.Config().VM.Libvirt
		v, err := p.virsh(l.URI.V)
		if err != nil {
			return err
		}
		where, err := v.pool(ctx, l.StoragePool.V)
		if err != nil {
			return err
		}
		var need uint64
		for _, i := range s.images {
			need += i.capacity + i.size
		}
		if need <= where.Available {
			return nil
		}
		ignore, _ := core.IgnoreDiskSpaceKey.Get(r)
		ok, err := confirmSpace(s.m.UI(), ignore, shortage{
			action: "create the machine", need: need, free: where.Available, path: where.Path,
		})
		if err != nil {
			return err
		}
		if !ok {
			return ErrDiskSpace.With("need", size(need)).With("free", size(where.Available)).With("path", where.Path)
		}
		return nil
	})
}

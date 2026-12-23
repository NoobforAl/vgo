package libvirt

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/NoobforAl/vgo/internal/box"
)

// image is one disk of a box: a qcow2 file that was checked.
type image struct {
	path     string
	size     uint64 // of the file
	capacity uint64 // of the disk in it
	changed  time.Time
}

// defaultImage is the disk of a box that lists none.
const defaultImage = "box.img"

// inspectBox looks at a box before anything is made from it. There are two
// forms: one disk in box.img, and a list of disks in metadata.json. The size the
// metadata gives is not used, because the disk says it itself.
func inspectBox(b box.Box) ([]image, error) {
	invalid := func(format string, args ...any) ([]image, error) {
		return nil, ErrBoxInvalid.With("name", b.Name).With("reason", fmt.Sprintf(format, args...))
	}
	if b.Architecture != "" && b.Architecture != "amd64" {
		return invalid("it is for %s, and vgo only runs x86-64 machines with libvirt", b.Architecture)
	}
	all, err := b.Metadata()
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the box
	}
	data, err := json.Marshal(all)
	if err != nil {
		return nil, fmt.Errorf("read the metadata of the box: %w", err)
	}
	type entry struct {
		Path   string `json:"path"`
		Format string `json:"format"`
	}
	var meta struct {
		Format string  `json:"format"`
		Disks  []entry `json:"disks"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return invalid("its metadata.json does not describe disks as a libvirt box does (%v)", err)
	}
	disks := meta.Disks
	if len(disks) == 0 {
		disks = []entry{{Path: defaultImage, Format: meta.Format}}
	}
	if len(disks) > maxDisks {
		return invalid("it has %d disks, and vgo takes at most %d", len(disks), maxDisks)
	}
	var out []image
	seen := map[string]bool{}
	for _, d := range disks {
		if d.Path == "" && len(disks) == 1 {
			d.Path = defaultImage
		}
		switch {
		case d.Path == "", d.Path == ".", d.Path == "..", d.Path != filepath.Base(d.Path):
			return invalid("the disk path %q is not the name of a file in the box", d.Path)
		case d.Format != "" && d.Format != "qcow2":
			return invalid("its disk %q has the format %q, and vgo only takes qcow2", d.Path, d.Format)
		case seen[d.Path]:
			return invalid("it lists the disk %q twice", d.Path)
		}
		seen[d.Path] = true
		path := filepath.Join(b.Dir, d.Path)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return invalid("it has no file %q", d.Path)
		}
		capacity, err := inspectImage(path)
		if reason, ok := errors.AsType[imageError](err); ok {
			return invalid("its disk %q %s", d.Path, string(reason))
		}
		if err != nil {
			return nil, err
		}
		out = append(out, image{
			path: path, capacity: capacity, changed: info.ModTime(),
			size: uint64(info.Size()), // #nosec G115 -- never negative
		})
	}
	return out, nil
}

// imageError says why a disk image is refused.
type imageError string

func (e imageError) Error() string { return string(e) }

// The fixed start of a qcow2 file, from docs/interop/qcow2 of QEMU.
const (
	qcowMagic         = 0x514649fb
	qcowHeader        = 72  // version 2
	qcowHeader3       = 104 // version 3
	qcowExternalData  = 1 << 2
	qcowKnownFeatures = 1<<0 | 1<<1 | 1<<3 | 1<<4 // dirty, corrupt, compression type, extended L2
)

// inspectImage returns the capacity of a qcow2 file and refuses one that names
// another file: QEMU, which runs with more rights than the box deserves, would
// open that. The few bytes this needs are read here and not by "qemu-img info",
// because looking at a crafted image with some versions of it opens the very
// file the image names (CVE-2024-4467).
func inspectImage(path string) (capacity uint64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("read the disk of the box: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	var h [qcowHeader3]byte
	n, err := io.ReadFull(f, h[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return 0, fmt.Errorf("read the disk of the box: %w", err)
	}
	word := binary.BigEndian.Uint32
	long := binary.BigEndian.Uint64
	version := word(h[4:])
	switch {
	case n < qcowHeader || word(h[0:]) != qcowMagic:
		return 0, imageError("is not a qcow2 file")
	case version != 2 && version != 3, version == 3 && n < qcowHeader3:
		return 0, imageError(fmt.Sprintf("is a qcow2 file of the unknown version %d", version))
	case long(h[8:]) != 0 || word(h[16:]) != 0:
		return 0, imageError("is based on another file (a qcow2 backing file)")
	case word(h[32:]) != 0:
		return 0, imageError("is encrypted")
	}
	if version == 3 {
		features := long(h[72:])
		if features&qcowExternalData != 0 {
			return 0, imageError("keeps its data in another file (a qcow2 external data file)")
		}
		if features&^uint64(qcowKnownFeatures) != 0 {
			return 0, imageError("uses qcow2 features vgo does not know")
		}
	}
	if capacity = long(h[24:]); capacity == 0 || capacity > 1<<62 {
		return 0, imageError("gives no usable size")
	}
	return capacity, nil
}

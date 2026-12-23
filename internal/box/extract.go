package box

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/NoobforAl/vgo/internal/ui"
)

const (
	// maxEntries bounds the memory a hostile archive can make vgo use.
	maxEntries = 100_000
	// maxBoxMetadata bounds the metadata.json inside a box.
	maxBoxMetadata = 1 << 20
	// maxLinkDepth bounds how many links resolving one link may follow.
	maxLinkDepth = 40
	// maxLinkSteps bounds the work of resolving all links: links through links
	// can otherwise multiply without end.
	maxLinkSteps = 1 << 20
)

// node is one path of the box to be.
type node struct {
	name     string
	kind     entryKind
	size     int64
	target   string
	implicit bool  // a parent that no entry named
	source   *node // of a link: the file it is a copy of
}

// plan is what unpacking an archive will create, checked before anything is
// written.
type plan struct {
	nodes    map[string]*node // by lower case name: some file systems fold case
	files    int              // regular files
	links    []*node
	metadata []byte // metadata.json, or nil
	total    uint64 // bytes of all files to be written
	steps    int    // spent on resolving links
}

// scan reads the whole archive once, refusing unsafe entries and adding up the
// sizes.
func scan(ctx context.Context, archive string) (*plan, error) {
	p := &plan{nodes: map[string]*node{}}
	err := readArchive(ctx, archive, func(e entry, body io.Reader) error {
		return p.add(e, body)
	})
	if err != nil {
		return nil, err
	}
	for _, link := range p.links {
		source, err := p.resolve(link, 0)
		if err != nil {
			return nil, err
		}
		if source == nil || source.kind != kindFile {
			return nil, unsafeEntry(link.name, "it links to a directory, and only links to files are supported")
		}
		link.source = source
		if err = p.grow(source.size); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (p *plan) grow(size int64) error {
	if size < 0 || p.total+uint64(size) > 1<<62 {
		return ErrUnpackage.With("reason", "its files are impossibly large")
	}
	p.total += uint64(size)
	return nil
}

// add records one entry and the directories above it.
func (p *plan) add(e entry, body io.Reader) error {
	name, err := cleanName(e.name)
	if err != nil {
		return err
	}
	if name == "" {
		if e.kind == kindDir {
			return nil
		}
		return unsafeEntry(e.name, "it has no name")
	}
	// A master record of a box could name any machine of the user.
	if strings.EqualFold(name, checksumsFile) || strings.EqualFold(name, MasterFile) {
		return unsafeEntry(e.name, "vgo keeps its own record under that name")
	}
	for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
		key := strings.ToLower(parent)
		switch n := p.nodes[key]; {
		case n == nil:
			p.nodes[key] = &node{name: parent, kind: kindDir, implicit: true}
		case n.kind != kindDir:
			return unsafeEntry(e.name, "it would be written through a file or a link")
		case n.name != parent:
			return unsafeEntry(e.name, "two directories differ only in case")
		}
	}
	key := strings.ToLower(name)
	if old := p.nodes[key]; old != nil {
		if old.kind == kindDir && e.kind == kindDir && old.name == name {
			old.implicit = false
			return nil
		}
		return unsafeEntry(e.name, "the archive holds it twice")
	}
	if len(p.nodes) >= maxEntries {
		return ErrUnpackage.With("reason", "it holds too many files")
	}
	added := &node{name: name, kind: e.kind, size: e.size, target: e.target}
	p.nodes[key] = added
	switch e.kind {
	case kindSymlink, kindHardlink:
		p.links = append(p.links, added)
	case kindFile:
		p.files++
		if err = p.grow(e.size); err != nil {
			return err
		}
		if name == metadataFile {
			if e.size > maxBoxMetadata {
				return ErrUnpackage.With("reason", "its metadata.json is too large")
			}
			p.metadata, err = io.ReadAll(body)
			if err != nil {
				return ErrUnpackage.With("reason", "metadata.json cannot be read").Wrap(err)
			}
		}
	}
	return nil
}

// resolve follows a link inside the archive, component by component, so that no
// chain of links can lead out of the box.
func (p *plan) resolve(link *node, depth int) (*node, error) {
	escape := func() error { return unsafeEntry(link.name, "its link target is outside the box") }
	if depth > maxLinkDepth {
		return nil, unsafeEntry(link.name, "too many levels of links")
	}
	target := strings.ReplaceAll(link.target, `\`, "/")
	if target == "" || strings.HasPrefix(target, "/") || strings.ContainsRune(target, ':') {
		return nil, escape()
	}
	// A symbolic link starts where it is; a hard link names a path of the box.
	at := "."
	if link.kind == kindSymlink {
		at = path.Dir(link.name)
	}
	found := &node{name: ".", kind: kindDir}
	if at != "." {
		found = p.nodes[strings.ToLower(at)]
	}
	for part := range strings.SplitSeq(target, "/") {
		if p.steps++; p.steps > maxLinkSteps {
			return nil, unsafeEntry(link.name, "its links are too tangled")
		}
		if part == "" || part == "." {
			continue
		}
		if found == nil || found.kind != kindDir {
			return nil, unsafeEntry(link.name, "its link target goes through a file")
		}
		if part == ".." {
			if at == "." {
				return nil, escape()
			}
			at = path.Dir(at)
		} else {
			at = path.Join(at, part)
		}
		if at == "." {
			found = &node{name: ".", kind: kindDir}
			continue
		}
		found = p.nodes[strings.ToLower(at)]
		if found == nil {
			return nil, unsafeEntry(link.name, "its link target is not in the box")
		}
		if found.kind == kindSymlink || found.kind == kindHardlink {
			next, err := p.resolve(found, depth+1)
			if err != nil || next == nil {
				return nil, err
			}
			found, at = next, next.name
		}
	}
	if found == nil {
		return nil, unsafeEntry(link.name, "its link target is not in the box")
	}
	return found, nil
}

// fileRecord is what was written to one file of a box.
type fileRecord struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// checksums is the record kept beside the files of a box.
type checksums struct {
	Version int                   `json:"version"`
	Files   map[string]fileRecord `json:"files"`
}

// taskWriter counts what goes through it.
type taskWriter struct{ task ui.Task }

func (w taskWriter) Write(b []byte) (int, error) {
	w.task.Add(int64(len(b)))
	return len(b), nil
}

// writeFile creates one file and returns what it wrote. It never follows the
// name out of root and never replaces anything.
func writeFile(root *os.Root, name string, body io.Reader, size int64, task ui.Task) (record fileRecord, err error) {
	local := filepath.FromSlash(name)
	if dir := filepath.Dir(local); dir != "." {
		if err = root.MkdirAll(dir, 0o700); err != nil {
			return record, fmt.Errorf("create the directory of %s: %w", name, err)
		}
	}
	f, err := root.OpenFile(local, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return record, fmt.Errorf("create %s: %w", name, err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	h := sha256.New()
	// One byte more than expected, to notice a file that grew.
	n, err := io.Copy(io.MultiWriter(f, h, taskWriter{task}), io.LimitReader(body, size+1))
	if err != nil {
		return record, ErrUnpackage.With("reason", name+" cannot be unpacked").Wrap(err)
	}
	if n != size {
		return record, ErrUnpackage.With("reason", name+" does not have the size the archive gives")
	}
	if err := f.Sync(); err != nil {
		return record, fmt.Errorf("save %s: %w", name, err)
	}
	return fileRecord{SHA256: hex.EncodeToString(h.Sum(nil)), Size: n}, nil
}

// extract writes the planned files of the archive into dir, which must be
// empty, and records their checksums there.
func extract(ctx context.Context, archive, dir string, p *plan, task ui.Task) (err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open the unpacking directory: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()

	record := checksums{Version: 1, Files: map[string]fileRecord{}}
	changed := ErrUnpackage.With("reason", "the archive changed while it was unpacked")
	err = readArchive(ctx, archive, func(e entry, body io.Reader) error {
		name, bad := cleanName(e.name)
		if bad != nil || name == "" {
			return bad
		}
		n := p.nodes[strings.ToLower(name)]
		if n == nil || n.kind != e.kind || e.kind == kindFile && (n.name != name || n.size != e.size) {
			return changed
		}
		switch e.kind {
		case kindDir:
			if failed := root.MkdirAll(filepath.FromSlash(name), 0o700); failed != nil {
				return fmt.Errorf("create the directory %s: %w", name, failed)
			}
		case kindFile:
			written, failed := writeFile(root, name, body, n.size, task)
			if failed != nil {
				return failed
			}
			record.Files[name] = written
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(record.Files) != p.files {
		return changed
	}
	// Links become copies, after every file is there.
	for _, link := range p.links {
		if link.source == nil {
			return changed
		}
		written, failed := copyWithin(ctx, root, link.source.name, link.name, link.source.size, task)
		if failed != nil {
			return failed
		}
		record.Files[link.name] = written
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("record the checksums: %w", err)
	}
	if err := root.WriteFile(checksumsFile, data, 0o600); err != nil {
		return fmt.Errorf("record the checksums: %w", err)
	}
	return nil
}

func copyWithin(ctx context.Context, root *os.Root, from, to string, size int64, task ui.Task) (record fileRecord, err error) {
	source, err := root.Open(filepath.FromSlash(from))
	if err != nil {
		return record, fmt.Errorf("copy %s: %w", from, err)
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	return writeFile(root, to, contextReader{ctx, source}, size, task)
}

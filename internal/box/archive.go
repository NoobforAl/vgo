package box

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode"
)

type entryKind int

const (
	kindDir entryKind = iota + 1
	kindFile
	kindSymlink
	kindHardlink
)

// entry is one member of an archive, as the archive wrote it.
type entry struct {
	name   string
	kind   entryKind
	size   int64
	target string // of a link
}

// maxLinkTarget bounds the target of a link stored as file content.
const maxLinkTarget = 4096

// visitor sees each entry. body holds the content of a file and is valid only
// during the call.
type visitor func(e entry, body io.Reader) error

// readArchive calls visit for every entry of a tar, tar.gz, tar.bz2 or zip
// file. The format is told by the content, never by the name.
func readArchive(ctx context.Context, file string, visit visitor) (err error) {
	f, err := os.Open(file)
	if err != nil {
		return fmt.Errorf("open the box: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()

	buffered := bufio.NewReader(f)
	magic, err := buffered.Peek(6)
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read the box: %w", err)
	}
	switch {
	case bytes.HasPrefix(magic, []byte("PK\x03\x04")), bytes.HasPrefix(magic, []byte("PK\x05\x06")):
		return readZip(ctx, f, visit)
	case bytes.HasPrefix(magic, []byte{0x1f, 0x8b}):
		gz, err := gzip.NewReader(contextReader{ctx, buffered})
		if err != nil {
			return ErrUnpackage.With("reason", "the gzip data is damaged").Wrap(err)
		}
		return readTar(gz, visit)
	case bytes.HasPrefix(magic, []byte("BZh")):
		return readTar(bzip2.NewReader(contextReader{ctx, buffered}), visit)
	case bytes.HasPrefix(magic, []byte{0xfd, '7', 'z', 'X', 'Z', 0}):
		return ErrUnpackage.With("reason", "it is compressed with xz, which vgo does not support. "+
			"Pack the box again with gzip or bzip2")
	case bytes.HasPrefix(magic, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		return ErrUnpackage.With("reason", "it is compressed with zstd, which vgo does not support. "+
			"Pack the box again with gzip or bzip2")
	default:
		return readTar(contextReader{ctx, buffered}, visit)
	}
}

func readTar(r io.Reader, visit visitor) error {
	tr := tar.NewReader(r)
	count := 0
	for ; ; count++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ErrUnpackage.With("reason", "it is not a readable tar, tar.gz, tar.bz2 or zip file").Wrap(err)
		}
		e := entry{name: h.Name, size: h.Size, target: h.Linkname}
		switch h.Typeflag {
		case tar.TypeXGlobalHeader:
			continue
		case tar.TypeDir:
			e.kind = kindDir
		case tar.TypeReg, tar.TypeGNUSparse:
			e.kind = kindFile
		case tar.TypeSymlink:
			e.kind = kindSymlink
		case tar.TypeLink:
			e.kind = kindHardlink
		default:
			return unsafeEntry(h.Name, "it is a device, a pipe or another special file")
		}
		if err := visit(e, tr); err != nil {
			return err
		}
	}
	if count == 0 {
		return ErrUnpackage.With("reason", "it holds no files")
	}
	// The checksum of a compressed stream is only checked at its end.
	if _, err := io.Copy(io.Discard, r); err != nil {
		return ErrUnpackage.With("reason", "the compressed data is damaged").Wrap(err)
	}
	return nil
}

func readZip(ctx context.Context, f *os.File, visit visitor) error {
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("read the box: %w", err)
	}
	zr, err := zip.NewReader(f, info.Size())
	if err != nil {
		return ErrUnpackage.With("reason", "the zip file is damaged").Wrap(err)
	}
	for _, member := range zr.File {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("read the box: %w", err)
		}
		if err := visitZipMember(ctx, member, visit); err != nil {
			return err
		}
	}
	return nil
}

func visitZipMember(ctx context.Context, member *zip.File, visit visitor) (err error) {
	const encrypted = 0x1
	if member.Flags&encrypted != 0 {
		return ErrUnpackage.With("reason", "the zip file is encrypted")
	}
	mode := member.Mode()
	e := entry{name: member.Name, kind: kindFile}
	switch {
	case mode.IsDir(), strings.HasSuffix(member.Name, `\`):
		return visit(entry{name: member.Name, kind: kindDir}, nil)
	case mode&fs.ModeSymlink != 0:
		e.kind = kindSymlink
	case !mode.IsRegular():
		return unsafeEntry(member.Name, "it is a device, a pipe or another special file")
	}
	if member.UncompressedSize64 > 1<<62 {
		return unsafeEntry(member.Name, "its size is impossible")
	}
	e.size = int64(member.UncompressedSize64)
	body, err := member.Open()
	if err != nil {
		return ErrUnpackage.With("reason", "a zip entry cannot be read").Wrap(err)
	}
	defer func() { err = errors.Join(err, body.Close()) }()
	if e.kind == kindSymlink {
		target, err := io.ReadAll(io.LimitReader(body, maxLinkTarget+1))
		if err != nil || len(target) > maxLinkTarget {
			return unsafeEntry(member.Name, "its link target cannot be read")
		}
		e.target, e.size = string(target), 0
	}
	return visit(e, contextReader{ctx, body})
}

func unsafeEntry(name, reason string) error {
	return ErrUnsafeArchive.With("entry", fmt.Sprintf("%q", name)).With("reason", reason)
}

// cleanName returns the slash separated path of an entry inside the box, or ""
// for the box itself. It refuses anything that could mean another place, on any
// operating system. Backslashes separate, as Vagrant unpacks them.
func cleanName(name string) (string, error) {
	slashed := strings.ReplaceAll(name, `\`, "/")
	if strings.HasPrefix(slashed, "/") {
		return "", unsafeEntry(name, "it is an absolute path")
	}
	var parts []string
	for part := range strings.SplitSeq(slashed, "/") {
		switch {
		case part == "" || part == ".":
			continue
		case part == "..":
			return "", unsafeEntry(name, `it leaves the box with ".."`)
		case strings.ContainsRune(part, ':'):
			return "", unsafeEntry(name, "it has a drive letter or a colon")
		case strings.TrimRight(part, ". ") != part:
			return "", unsafeEntry(name, "a part of it ends with a dot or a space")
		case strings.ContainsFunc(part, unicode.IsControl) || strings.ContainsAny(part, `<>"|?*`):
			return "", unsafeEntry(name, "it has a character that file names cannot hold")
		}
		parts = append(parts, part)
	}
	return path.Join(parts...), nil
}

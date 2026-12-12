// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package box

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/NoobforAl/vgo/internal/ui"
)

// Repackage writes the files of an installed box into a .box file (tar.gz) at
// out, replacing what is there. A failed run leaves out as it was.
func (s *Store) Repackage(ctx context.Context, b Box, out string) (err error) {
	dir, err := s.boxPath(b)
	if err != nil {
		return err
	}
	if err = s.home.Check(); err != nil {
		return fmt.Errorf("repackage box %s: %w", b.Name, err)
	}
	if !isFile(filepath.Join(dir, metadataFile)) {
		return ErrNotFound.With("name", b.Name)
	}
	if out, err = s.absPath(out); err != nil {
		return err
	}
	if rel, outside := filepath.Rel(s.root(), out); outside == nil && filepath.IsLocal(rel) {
		return ErrInvalidOptions.With("reason", "The new box file cannot be written into the box store.")
	}
	files, err := boxFiles(dir)
	if err != nil {
		return fmt.Errorf("repackage box %s: %w", b.Name, err)
	}
	var total int64
	for _, name := range files {
		info, failed := os.Lstat(filepath.Join(dir, filepath.FromSlash(name)))
		if failed != nil {
			return fmt.Errorf("repackage box %s: %w", b.Name, failed)
		}
		if !info.Mode().IsRegular() {
			return ErrUnsafeArchive.With("entry", name).With("reason", "it is not a regular file")
		}
		total += info.Size()
	}

	tmp, err := os.CreateTemp(filepath.Dir(out), "."+filepath.Base(out)+".tmp-*")
	if err != nil {
		return fmt.Errorf("repackage box %s: %w", b.Name, err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, ignoreClosed(tmp.Close()), ignoreMissing(os.Remove(tmp.Name())))
		}
	}()
	task := s.progress.Start("Packaging "+b.Name, total, ui.Bytes)
	err = writeBox(ctx, tmp, dir, files, task)
	task.Finish(err)
	if err != nil {
		return fmt.Errorf("repackage box %s: %w", b.Name, err)
	}
	if err := errors.Join(tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("repackage box %s: %w", b.Name, err)
	}
	if err := rename(tmp.Name(), out); err != nil {
		return fmt.Errorf("repackage box %s: %w", b.Name, err)
	}
	return nil
}

func ignoreClosed(err error) error {
	if errors.Is(err, fs.ErrClosed) {
		return nil
	}
	return err
}

func ignoreMissing(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func writeBox(ctx context.Context, w io.Writer, dir string, files []string, task ui.Task) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	for _, name := range files {
		if err := addFile(ctx, tw, dir, name, task); err != nil {
			return err
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		return fmt.Errorf("finish the box file: %w", err)
	}
	return nil
}

func addFile(ctx context.Context, tw *tar.Writer, dir, name string, task ui.Task) (err error) {
	f, err := os.Open(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		return fmt.Errorf("open %s: %w", name, err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	header := &tar.Header{
		Typeflag: tar.TypeReg, Name: name, Size: info.Size(), Mode: 0o644, ModTime: info.ModTime(),
	}
	if err := tw.WriteHeader(header); err != nil {
		return fmt.Errorf("add %s: %w", name, err)
	}
	if _, err := io.Copy(io.MultiWriter(tw, taskWriter{task}), contextReader{ctx, f}); err != nil {
		return fmt.Errorf("add %s: %w", name, err)
	}
	return nil
}

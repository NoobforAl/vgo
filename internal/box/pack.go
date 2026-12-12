// SPDX-License-Identifier: MIT

package box

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/NoobforAl/vgo/internal/ui"
)

// Pack writes the files under dir into a new box file (tar.gz) at out, which
// must not exist: the error is then fs.ErrExist. A failed run leaves nothing at
// out. Only its owner may read the file, as a box may hold a private key.
func Pack(ctx context.Context, dir, out string, progress ui.Progress) (err error) {
	files, err := boxFiles(dir)
	if err != nil {
		return fmt.Errorf("pack the box: %w", err)
	}
	var total int64
	for _, name := range files {
		info, failed := os.Lstat(filepath.Join(dir, filepath.FromSlash(name)))
		if failed != nil {
			return fmt.Errorf("pack the box: %w", failed)
		}
		if !info.Mode().IsRegular() {
			return ErrUnsafeArchive.With("entry", name).With("reason", "it is not a regular file")
		}
		total += info.Size()
	}

	tmp, err := os.CreateTemp(filepath.Dir(out), "."+filepath.Base(out)+".tmp-*")
	if err != nil {
		return fmt.Errorf("pack the box: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, ignoreClosed(tmp.Close()), ignoreMissing(os.Remove(tmp.Name())))
		}
	}()
	task := progress.Start("Compressing "+filepath.Base(out), total, ui.Bytes)
	err = writeBox(ctx, tmp, dir, files, task)
	task.Finish(err)
	if err != nil {
		return fmt.Errorf("pack the box: %w", err)
	}
	if err := errors.Join(tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("pack the box: %w", err)
	}
	// Somebody may have made the file while this one was written.
	if _, err := os.Lstat(out); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			err = fs.ErrExist
		}
		return fmt.Errorf("pack the box into %s: %w", out, err)
	}
	if err := rename(tmp.Name(), out); err != nil {
		return fmt.Errorf("pack the box: %w", err)
	}
	return nil
}

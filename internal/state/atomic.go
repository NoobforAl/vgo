package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Another process (or a virus scanner) holding a file makes Windows fail a
// rename, an open or a delete for a moment, so those are retried this long.
const (
	retryFor   = 2 * time.Second
	retryFirst = time.Millisecond
	retryMax   = 50 * time.Millisecond
)

// WriteFileAtomic replaces the file at path with data: readers see the old
// content or the new, never a part. The directory must exist. It applies no
// ownership guard; Home and Project do that for their own files.
func WriteFileAtomic(path string, data []byte, perm fs.FileMode) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("write %q: %w", path, err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(fmt.Errorf("write %q: %w", path, err), ignoreMissing(os.Remove(tmp.Name())))
		}
	}()
	_, writeErr := tmp.Write(data)
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return fmt.Errorf("save the temporary file: %w", err)
	}
	if err := os.Chmod(tmp.Name(), perm); err != nil {
		return fmt.Errorf("set permissions: %w", err)
	}
	return retry(func() error { return os.Rename(tmp.Name(), path) })
}

// readFile is os.ReadFile for files that may be replaced while being read.
func readFile(path string) (data []byte, err error) {
	err = retry(func() error {
		var readErr error
		if data, readErr = os.ReadFile(path); readErr != nil {
			return fmt.Errorf("read file: %w", readErr)
		}
		return nil
	})
	return data, err
}

func retry(op func() error) error {
	deadline := time.Now().Add(retryFor)
	for wait := retryFirst; ; wait = min(2*wait, retryMax) {
		err := op()
		if err == nil || !transient(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(wait)
	}
}

func ignoreMissing(err error) error {
	if missing(err) {
		return nil
	}
	return err
}

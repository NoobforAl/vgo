// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package upload

import (
	"archive/tar"
	archivezip "archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
)

var errLink = errors.New("the directory contains a link to itself")

// add puts one file or directory into an archive under name.
type add func(name string, info fs.FileInfo, source string) error

// pack writes an archive of source to a new file of this computer. A file is in
// it under name; of a directory, its contents are.
func pack(kind, source, name string, directory bool) (archive string, err error) {
	f, err := os.CreateTemp("", "vagrant-upload-*."+kind)
	if err != nil {
		return "", fmt.Errorf("compress %s: %w", source, err)
	}
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			err = errors.Join(fmt.Errorf("compress %s: %w", source, err), os.Remove(f.Name()))
			archive = ""
		}
	}()

	put, finish := tarball(f)
	if kind == zip {
		put, finish = zipped(f)
	}
	if directory {
		err = walk(source, "", nil, put)
	} else {
		var info fs.FileInfo
		if info, err = os.Stat(source); err == nil {
			err = put(name, info, source)
		}
	}
	return f.Name(), errors.Join(err, finish())
}

// walk adds what is in dir. It follows links, as an upload does.
func walk(dir, prefix string, above []fs.FileInfo, put add) error {
	self, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("read the directory: %w", err)
	}
	if slices.ContainsFunc(above, func(a fs.FileInfo) bool { return os.SameFile(a, self) }) {
		return errLink
	}
	above = append(above, self)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read the directory: %w", err)
	}
	for _, e := range entries {
		source, name := filepath.Join(dir, e.Name()), path.Join(prefix, e.Name())
		info, err := os.Stat(source)
		if err != nil {
			return fmt.Errorf("read the file: %w", err)
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a file or a directory", source)
		}
		if err := put(name, info, source); err != nil {
			return err
		}
		if info.IsDir() {
			if err := walk(source, name, above, put); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFile(w io.Writer, source string) (err error) {
	f, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("open the file: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if _, err = io.Copy(w, f); err != nil {
		return fmt.Errorf("copy %s into the archive: %w", source, err)
	}
	return nil
}

func tarball(out io.Writer) (add, func() error) {
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	put := func(name string, info fs.FileInfo, source string) error {
		header := &tar.Header{
			Name: name, Mode: int64(info.Mode().Perm()), ModTime: info.ModTime(),
			Typeflag: tar.TypeReg, Size: info.Size(),
		}
		if info.IsDir() {
			header.Typeflag, header.Name, header.Size = tar.TypeDir, name+"/", 0
		}
		if err := tw.WriteHeader(header); err != nil {
			return fmt.Errorf("add %s to the archive: %w", source, err)
		}
		if info.IsDir() {
			return nil
		}
		return copyFile(tw, source)
	}
	return put, func() error { return errors.Join(tw.Close(), gz.Close()) }
}

func zipped(out io.Writer) (add, func() error) {
	zw := archivezip.NewWriter(out)
	put := func(name string, info fs.FileInfo, source string) error {
		header := &archivezip.FileHeader{Name: name, Method: archivezip.Deflate, Modified: info.ModTime()}
		header.SetMode(info.Mode())
		if info.IsDir() {
			header.Name, header.Method = name+"/", archivezip.Store
		}
		w, err := zw.CreateHeader(header)
		if err != nil {
			return fmt.Errorf("add %s to the archive: %w", source, err)
		}
		if info.IsDir() {
			return nil
		}
		return copyFile(w, source)
	}
	return put, zw.Close
}

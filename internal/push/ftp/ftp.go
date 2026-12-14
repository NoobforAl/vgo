// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

// Package ftp is the "ftp" push: it uploads files of the project by FTP, or by
// SFTP when secure is set.
package ftp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/push"
)

// Errors this package raises. None of them names a password.
var (
	ErrDirectory = apperr.New("push_ftp_directory",
		"The dir of the push is not a directory that can be read:\n\n%{path}")
	ErrOutside = apperr.New("push_ftp_outside_project",
		"A link leads out of the project, so vgo does not follow it:\n\n"+
			"  %{path} -> %{target}\n\nTo upload what is there, name it by its own path.")
	ErrPattern  = apperr.New("push_ftp_pattern", "The pattern %{pattern} cannot be read")
	ErrSameName = apperr.New("push_ftp_same_name",
		"Two files would be uploaded as %{remote}:\n\n  %{first}\n  %{second}")
	ErrName = apperr.New("push_ftp_name",
		"A file name with control characters cannot be uploaded: %{name}")
)

// uploader is a connection that files can be sent over.
type uploader interface {
	mkdirAll(dir string) error
	put(name string, content io.Reader) error
	close() error
}

// Run uploads the files cfg selects. cfg must have passed config.Push.Validate.
func Run(ctx context.Context, env push.Env, cfg config.FTPPush) (err error) {
	files, skipped, err := selectFiles(env, cfg)
	if err != nil {
		return err
	}
	for _, s := range skipped {
		env.UI.Warn("Warning: " + s)
	}
	// A line break in a path would be a command of its own to an FTP server. The
	// destination is part of every path.
	for _, f := range files {
		if remote := path.Join(cfg.Destination.V, f.remote); strings.ContainsFunc(remote, unicode.IsControl) {
			return ErrName.With("name", strconv.Quote(remote))
		}
	}
	warnPassword(env, cfg, files)

	secure := cfg.Secure.V
	port := 21
	if secure {
		port = 22
	}
	addr := address(cfg.Host.V, port)
	env.UI.Info(fmt.Sprintf("Uploading %d files in %s to %s@%s:%s",
		len(files), env.Root, cfg.Username.V, cfg.Host.V, cfg.Destination.V))

	var to uploader
	if secure {
		to, err = dialSFTP(ctx, env.Platform, addr, cfg.Username.V, cfg.Password.V)
	} else {
		env.UI.Warn("Warning: FTP is not encrypted: the user name, the password and the files cross\n" +
			"the network as they are. Set secure = true to use SFTP.")
		to, err = dialFTP(ctx, addr, cfg.Username.V, cfg.Password.V)
	}
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := to.close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()

	for _, f := range files {
		if err = ctx.Err(); err != nil {
			return fmt.Errorf("upload: %w", err)
		}
		remote := path.Join(cfg.Destination.V, f.remote)
		env.UI.Info("Uploading " + f.local + " => " + remote)
		if err = send(to, f, remote); err != nil {
			// A closed connection is how a cancel shows.
			if ctx.Err() != nil {
				return fmt.Errorf("upload %s: %w", f.local, ctx.Err())
			}
			return err
		}
	}
	return nil
}

func send(to uploader, f file, remote string) (err error) {
	content, err := f.open()
	if err != nil {
		return err
	}
	defer func() { _ = content.Close() }() // reading only
	if err = to.mkdirAll(path.Dir(remote)); err != nil {
		return err
	}
	return to.put(remote, content)
}

// warnPassword says when the file holding the password is itself uploaded, which
// a web server would then hand to anybody.
func warnPassword(env push.Env, cfg config.FTPPush, files []file) {
	if cfg.Password.V == "" || cfg.Password.Pos.File == "" {
		return
	}
	written, err := os.Stat(cfg.Password.Pos.File)
	if err != nil {
		return
	}
	same := func(f file) bool {
		info, err := os.Stat(f.local)
		return err == nil && os.SameFile(info, written)
	}
	if i := slices.IndexFunc(files, same); i >= 0 {
		env.UI.Warn("Warning: " + files[i].local + " holds the password of this push and is uploaded with\n" +
			"the rest. Add it to exclude.")
	}
}

// address adds the usual port to a host that names none.
func address(host string, port int) string {
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host
	}
	bare, ok := strings.CutPrefix(host, "[")
	if ok {
		bare = strings.TrimSuffix(bare, "]")
	}
	return net.JoinHostPort(bare, strconv.Itoa(port))
}

// joinClose adds the error of a close to what already failed.
func joinClose(err error, closer io.Closer) error {
	if closeErr := closer.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
		return errors.Join(err, closeErr)
	}
	return err
}

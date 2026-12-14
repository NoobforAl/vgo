package ftp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/platform"
)

// Errors of the SFTP client.
var (
	ErrSFTPConnect = apperr.New("push_sftp_connect", "Cannot connect to %{host} by SFTP")
	ErrSFTP        = apperr.New("push_sftp", "The SFTP server %{host} refused to %{action}: %{reply}")
)

const (
	// sftpTimeout is how long the connection may be silent while the server is
	// expected to answer.
	sftpTimeout = time.Minute
	// sftpWindow writes of one file may wait for their answer, so that a far
	// server does not make each one cost a round trip.
	sftpWindow = 32
)

// sftpClient uploads with github.com/pkg/sftp over a connection whose host key
// was checked.
type sftpClient struct {
	ctx     context.Context
	host    string
	client  *ssh.Client
	files   *sftp.Client
	made    map[string]bool
	unwatch func() bool
}

// idleConn fails a read or a write that the server leaves hanging.
type idleConn struct {
	net.Conn
	timeout time.Duration
}

func (c idleConn) Read(p []byte) (int, error) {
	if err := c.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, fmt.Errorf("set the time limit: %w", err)
	}
	n, err := c.Conn.Read(p)
	switch {
	case errors.Is(err, io.EOF):
		return n, io.EOF // readers compare it by value
	case err != nil:
		return n, fmt.Errorf("receive: %w", err)
	}
	return n, nil
}

func (c idleConn) Write(p []byte) (int, error) {
	if err := c.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, fmt.Errorf("set the time limit: %w", err)
	}
	n, err := c.Conn.Write(p)
	if err != nil {
		return n, fmt.Errorf("send: %w", err)
	}
	return n, nil
}

func dialSFTP(ctx context.Context, p platform.Platform, addr, user, password string) (*sftpClient, error) {
	auth, err := authMethods(p, password)
	if err != nil {
		return nil, err
	}
	keys, err := newHostKeys(p, addr)
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, ErrSFTPConnect.With("host", addr).Wrap(err)
	}
	c := &sftpClient{ctx: ctx, host: addr, made: map[string]bool{}}
	c.unwatch = context.AfterFunc(ctx, func() { _ = conn.Close() })
	fail := func(err error) (*sftpClient, error) {
		c.unwatch()
		if c.client != nil {
			return nil, joinClose(err, c.client)
		}
		return nil, joinClose(err, conn)
	}

	connection, channels, requests, err := ssh.NewClientConn(idleConn{conn, sftpTimeout}, addr, &ssh.ClientConfig{
		User: user, Auth: auth, HostKeyCallback: keys.check, HostKeyAlgorithms: keys.algorithms,
	})
	if err != nil {
		if keys.failed != nil {
			return fail(keys.failed)
		}
		if known := keys.otherType(err); known != nil {
			return fail(known)
		}
		return fail(c.lost(err))
	}
	c.client = ssh.NewClient(connection, channels, requests)
	if c.files, err = sftp.NewClient(c.client, sftp.UseConcurrentWrites(true)); err != nil {
		return fail(c.lost(fmt.Errorf("the server offers no SFTP: %w", err)))
	}
	return c, nil
}

func (c *sftpClient) lost(err error) error {
	if c.ctx.Err() != nil {
		err = c.ctx.Err()
	}
	return ErrSFTPConnect.With("host", c.host).Wrap(err)
}

// failed tells what the server refused from a connection that is gone.
func (c *sftpClient) failed(action string, err error) error {
	var status *sftp.StatusError
	// The library says ENOTDIR itself when a file is where a directory is to
	// be made.
	refused := errors.As(err, &status) || errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrNotExist) ||
		errors.Is(err, syscall.ENOTDIR)
	if c.ctx.Err() != nil || !refused {
		return c.lost(err)
	}
	return ErrSFTP.With("host", c.host).With("action", action).With("reply", err.Error()).Wrap(err)
}

func (c *sftpClient) mkdirAll(dir string) error {
	if dir == "." || dir == "/" || c.made[dir] {
		return nil
	}
	if err := c.files.MkdirAll(dir); err != nil {
		return c.failed("make the directory "+dir, err)
	}
	c.made[dir] = true
	return nil
}

// localFile remembers why reading the local file failed, to tell it from what the
// server says.
type localFile struct {
	r   io.Reader
	err error
}

func (s *localFile) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	switch {
	case errors.Is(err, io.EOF):
		return n, io.EOF // readers compare it by value
	case err != nil:
		s.err = err
		return n, fmt.Errorf("read: %w", err)
	}
	return n, nil
}

func (c *sftpClient) put(name string, content io.Reader) error {
	f, err := c.files.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return c.failed("open "+name, err)
	}
	local := &localFile{r: content}
	_, written := f.ReadFromWithConcurrency(local, sftpWindow)
	closed := f.Close()
	switch {
	case local.err != nil:
		return fmt.Errorf("read the file for %s: %w", name, local.err)
	case written != nil:
		return c.failed("write "+name, written)
	case closed != nil:
		return c.failed("close "+name, closed)
	}
	return nil
}

func (c *sftpClient) close() error {
	c.unwatch()
	// The files are written and closed; closing the connection loses nothing.
	_ = c.files.Close()
	return joinClose(nil, c.client)
}

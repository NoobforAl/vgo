package ftp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"path"
	"strings"
	"sync"
	"time"
	"unicode"

	library "github.com/jlaffaye/ftp"

	"github.com/NoobforAl/vgo/internal/apperr"
)

// Errors of the FTP client.
var (
	ErrFTPConnect = apperr.New("push_ftp_connect", "Cannot talk to the FTP server %{host}")
	ErrFTPReply   = apperr.New("push_ftp_reply", "The FTP server %{host} refused %{command}:\n\n%{reply}")
)

const (
	dialTimeout = 30 * time.Second
	// ftpTimeout is how long a transfer may stand still.
	ftpTimeout = time.Minute
	// A server may take long to put a large file on its disk before it answers.
	ftpReplyTimeout = 10 * time.Minute
)

// ftpClient uploads with github.com/jlaffaye/ftp, in passive mode. The library
// connects the data of a transfer to the address of the server, not to the one
// the server names: that is often wrong behind NAT, and a hostile server could
// name a third computer.
type ftpClient struct {
	ctx    context.Context
	host   string
	server *library.ServerConn
	home   string // the directory after logging in, if the server told
	made   map[string]bool

	mu      sync.Mutex
	watched []func() bool // stop the watching of the connections
}

// dial connects for the library: the first connection carries the commands, the
// later ones the files. Each fails when it stands still, and closes when the
// user interrupts.
func (c *ftpClient) dial(network, address string) (net.Conn, error) {
	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(c.ctx, network, address)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", address, err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	wait := ftpTimeout
	if len(c.watched) == 0 {
		wait = ftpReplyTimeout
	}
	c.watched = append(c.watched, context.AfterFunc(c.ctx, func() { _ = conn.Close() }))
	return idleConn{conn, wait}, nil
}

func (c *ftpClient) unwatch() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, stop := range c.watched {
		stop()
	}
}

func dialFTP(ctx context.Context, addr, user, password string) (*ftpClient, error) {
	// A line break would start a command of its own.
	if strings.ContainsFunc(user, unicode.IsControl) || strings.ContainsFunc(password, unicode.IsControl) {
		return nil, ErrFTPConnect.With("host", addr).
			Wrap(errors.New("the user name or password has control characters"))
	}
	c := &ftpClient{ctx: ctx, host: addr, made: map[string]bool{}}
	server, err := library.Dial(addr, library.DialWithDialFunc(c.dial))
	if err != nil {
		c.unwatch()
		return nil, c.failed("the connection", err)
	}
	c.server = server
	if err = server.Login(user, password); err != nil {
		err = c.failed("the login of "+user, err)
		// The server may be gone already; why the login failed is what counts.
		_ = c.close()
		return nil, err
	}
	// A server that does not say where the login is: paths are used as written.
	if home, err := server.CurrentDir(); err == nil {
		c.home = home
	}
	return c, nil
}

// failed tells what the server refused from a connection that is gone. The
// errors never hold the command, which may carry the password.
func (c *ftpClient) failed(command string, err error) error {
	if c.ctx.Err() != nil {
		return ErrFTPConnect.With("host", c.host).Wrap(c.ctx.Err())
	}
	if reply, ok := errors.AsType[*textproto.Error](err); ok {
		return ErrFTPReply.With("host", c.host).With("command", command).
			With("reply", fmt.Sprintf("%d %s", reply.Code, reply.Msg))
	}
	return ErrFTPConnect.With("host", c.host).Wrap(err)
}

// absolute places a relative path under the directory of the login.
func (c *ftpClient) absolute(name string) string {
	if !path.IsAbs(name) && path.IsAbs(c.home) {
		return path.Join(c.home, name)
	}
	return name
}

// mkdirAll makes dir and what is above it. CWD asks whether one is there, which
// works on every server; all other paths are whole, so where it leaves the
// server does not matter.
func (c *ftpClient) mkdirAll(dir string) error {
	dir = c.absolute(dir)
	if dir == "." || dir == "/" {
		return nil
	}
	prefix := ""
	if path.IsAbs(dir) {
		prefix = "/"
	}
	for part := range strings.SplitSeq(strings.Trim(dir, "/"), "/") {
		prefix = path.Join(prefix, part)
		if c.made[prefix] {
			continue
		}
		// With no directory of the login to start from, stay where we are.
		if path.IsAbs(prefix) && c.server.ChangeDir(prefix) == nil {
			c.made[prefix] = true
			continue
		}
		if err := c.server.MakeDir(prefix); err != nil {
			// 550 is "it is there already" for a relative path; the upload
			// says if it is not.
			var reply *textproto.Error
			there := !path.IsAbs(prefix) && errors.As(err, &reply) && reply.Code == library.StatusFileUnavailable
			if !there {
				return c.failed("MKD "+prefix, err)
			}
		}
		c.made[prefix] = true
	}
	return nil
}

func (c *ftpClient) put(name string, content io.Reader) error {
	name = c.absolute(name)
	local := &localFile{r: content}
	err := c.server.Stor(name, local)
	switch {
	case local.err != nil:
		return fmt.Errorf("read the file for %s: %w", name, local.err)
	case err != nil:
		return c.failed("STOR "+name, err)
	}
	return nil
}

func (c *ftpClient) close() error {
	// The files are there; a server that says no goodbye changes nothing.
	_ = c.server.Quit()
	c.unwatch()
	return nil
}

// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	xssh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/NoobforAl/vgo/internal/core"
)

// connection is one established SSH connection.
type connection struct {
	client        *xssh.Client
	address, user string
	forwardAgent  bool

	closeOnce sync.Once
	closed    chan struct{}
	onClose   []io.Closer
}

func (conn *connection) close() {
	conn.closeOnce.Do(func() {
		close(conn.closed)
		_ = conn.client.Close() // it may be broken, which is why it is closed
		for _, c := range conn.onClose {
			_ = c.Close()
		}
	})
}

// aliveWait is how long a connection has to answer before it is dropped.
const aliveWait = 5 * time.Second

// ping sends a keepalive request and waits for the answer, which may be "no".
func (conn *connection) ping(wait time.Duration) bool {
	answered := make(chan error, 1)
	go func() {
		_, _, err := conn.client.SendRequest("keepalive@openssh.com", true, nil)
		answered <- err
	}()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case err := <-answered:
		return err == nil
	case <-conn.closed:
	case <-timer.C:
	}
	return false
}

func (conn *connection) alive() bool {
	select {
	case <-conn.closed:
		return false
	default:
		return conn.ping(aliveWait)
	}
}

// keepAlive asks the server now and then, so that idle connections stay and dead
// ones are noticed.
func (conn *connection) keepAlive(every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-conn.closed:
			return
		case <-ticker.C:
			if !conn.ping(3 * max(every, aliveWait)) {
				conn.close()
				return
			}
		}
	}
}

// connectError is a failure that trying again may repair.
type connectError struct {
	short string // the line shown while waiting
	err   error
}

func (e *connectError) Error() string { return e.err.Error() }
func (e *connectError) Unwrap() error { return e.err }

func (c *Communicator) address(info *core.SSHInfo) string {
	host, port := info.Host, info.Port
	if host == "" {
		host = c.cfg.Default.Host.V
	}
	if port == 0 {
		port = c.cfg.Default.Port.V
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func (c *Communicator) username(info *core.SSHInfo) string {
	switch {
	case c.cfg.Username.V != "":
		return c.cfg.Username.V
	case info.Username != "":
		return info.Username
	default:
		return c.cfg.Default.Username.V
	}
}

func isLoopback(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// hostKeyCheck applies config.ssh.verify_host_key. Vagrant keeps no list of
// known hosts, so accept_new remembers a key for the life of the communicator.
func (c *Communicator) hostKeyCheck(address string) xssh.HostKeyCallback {
	mode := c.cfg.VerifyHostKey.V
	return func(_ string, _ net.Addr, key xssh.PublicKey) error {
		switch {
		case mode == "never", mode == "accepts_new_or_local_tunnel" && isLoopback(address):
			return nil
		}
		c.hostMu.Lock()
		defer c.hostMu.Unlock()
		known, ok := c.hostKeys[address]
		if !ok {
			c.hostKeys[address] = key.Marshal()
			return nil
		}
		if !bytes.Equal(known, key.Marshal()) {
			return ErrHostKey.With("address", address).With("mode", mode)
		}
		return nil
	}
}

// dialLocked connects and logs in once. c.mu is held.
func (c *Communicator) dialLocked(ctx context.Context, info *core.SSHInfo, auth []xssh.AuthMethod) (*connection, error) {
	address, user := c.address(info), c.username(info)
	failure := func(short string, err error) error {
		return ErrConnect.With("address", address).With("reason", short).Wrap(&connectError{short: short, err: err})
	}
	timeout := time.Duration(c.cfg.ConnectTimeout.V) * time.Second

	raw, err := c.open(ctx, address, user, timeout)
	if err != nil {
		if stop := stopped(ctx); stop != nil {
			return nil, stop
		}
		if dialing, ok := errors.AsType[*dialError](err); ok {
			return nil, failure(describe(dialing.err), err)
		}
		return nil, err // a proxy command that cannot be run as written
	}

	// The server must speak within connect_timeout and finish within the
	// handshake limit. Ending the context ends the wait too.
	guard := &guardedConn{Conn: raw, rest: c.handshake}
	guard.arm(timeout)
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })

	config := &xssh.ClientConfig{
		User:            user,
		Auth:            auth,
		HostKeyCallback: c.hostKeyCheck(address),
	}
	if c.cfg.DisableDeprecatedAlgorithms.V {
		config.HostKeyAlgorithms = slices.Clone(xssh.SupportedAlgorithms().HostKeys)
	}
	sshConn, channels, requests, err := xssh.NewClientConn(guard, address, config)

	timedOut := guard.disarm()
	interrupted := !stop()
	if err != nil {
		_ = raw.Close() // nothing was sent that could be lost
		if stop := stopped(ctx); interrupted && stop != nil {
			return nil, stop
		}
		switch {
		case errors.Is(err, ErrHostKey):
			return nil, ErrHostKey.With("address", address).With("mode", c.cfg.VerifyHostKey.V)
		case strings.Contains(err.Error(), "unable to authenticate"):
			// x/crypto gives this failure no type of its own.
			return nil, ErrAuthentication.Wrap(err)
		case timedOut:
			return nil, failure("Connection timeout.", err)
		default:
			return nil, failure(describe(err), err)
		}
	}

	conn := &connection{
		client:  xssh.NewClient(sshConn, channels, requests),
		address: address,
		user:    user,
		closed:  make(chan struct{}),
	}
	c.forwardAgent(ctx, conn)
	if c.cfg.KeepAlive.V {
		go conn.keepAlive(c.keepAlive)
	}
	return conn, nil
}

// open makes the stream that SSH runs over.
func (c *Communicator) open(ctx context.Context, address, user string, timeout time.Duration) (net.Conn, error) {
	if c.cfg.ProxyCommand.V != "" {
		return c.startProxy(ctx, address, user)
	}
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, &dialError{err}
	}
	return conn, nil
}

type dialError struct{ err error }

func (e *dialError) Error() string { return e.err.Error() }
func (e *dialError) Unwrap() error { return e.err }

// describe says in a few words why connecting failed, as Vagrant does.
func describe(err error) string {
	var timeout net.Error
	text := err.Error()
	switch {
	case errors.As(err, &timeout) && timeout.Timeout():
		return "Connection timeout."
	case strings.Contains(text, "refused"):
		return "Connection refused."
	case strings.Contains(text, "reset by peer"), strings.Contains(text, "forcibly closed"):
		return "Connection reset."
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.ErrClosedPipe):
		return "Remote connection disconnect."
	default:
		return text
	}
}

// guardedConn closes a connection whose handshake takes too long. Timers are
// used because a proxy command has no deadlines.
type guardedConn struct {
	net.Conn
	rest time.Duration

	mu       sync.Mutex
	timer    *time.Timer
	spoke    bool
	done     bool
	timedOut bool
}

func (g *guardedConn) arm(d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.timer = time.AfterFunc(d, g.expire)
}

func (g *guardedConn) expire() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.done {
		g.timedOut = true
		_ = g.Close()
	}
}

// disarm stops the timer and reports whether it fired.
func (g *guardedConn) disarm() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.done = true
	g.timer.Stop()
	return g.timedOut
}

func (g *guardedConn) Read(p []byte) (int, error) {
	n, err := g.Conn.Read(p)
	if n > 0 {
		g.mu.Lock()
		if !g.spoke && !g.done && g.timer.Stop() {
			g.timer.Reset(g.rest)
		}
		g.spoke = true
		g.mu.Unlock()
	}
	// The SSH library compares with io.EOF, which must come through as it is.
	if errors.Is(err, io.EOF) {
		return n, io.EOF
	}
	if err != nil {
		return n, fmt.Errorf("read from the server: %w", err)
	}
	return n, nil
}

// forwardAgent offers the user's SSH agent to the machine, if asked to.
func (c *Communicator) forwardAgent(ctx context.Context, conn *connection) {
	if !c.cfg.ForwardAgent.V {
		return
	}
	local := c.dialAgent(ctx)
	if local == nil {
		c.warnOnceLocked("config.ssh.forward_agent is set, but no SSH agent is running on this computer.")
		return
	}
	if err := agent.ForwardToAgent(conn.client, agent.NewClient(local)); err != nil {
		c.warnOnceLocked("The SSH agent cannot be forwarded: " + err.Error())
		_ = local.Close()
		return
	}
	conn.forwardAgent = true
	conn.onClose = append(conn.onClose, local)
}

// Package ssh is the communicator that reaches a machine with SSH: it runs
// commands in it, copies files, and replaces Vagrant's insecure key.
//
// It honours of config.ssh: connect_retries, connect_retry_delay,
// connect_timeout, username, password, keys_only, verify_host_key (not
// "always"), disable_deprecated_algorithms, keep_alive, shell, sudo_command,
// pty, export_command_template, forward_agent, forward_env, proxy_command,
// remote_user, insert_key and key_type. host, port, guest_port and
// private_key_path are applied by the provider. forward_x11, compression,
// dsa_authentication, extra_args and ssh_command only concern the ssh program
// that "vgo ssh" starts, as in Vagrant. "config" is an error.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package ssh

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
)

// Info gives how to reach the machine, or nil, nil while it is not ready.
type Info = func(context.Context) (*core.SSHInfo, error)

// Communicator talks to one machine. It connects when first used and keeps the
// connection. It is safe for use by several goroutines.
type Communicator struct {
	m    core.MachineContext
	cfg  *config.SSH
	info Info

	// What tests replace.
	runner        process.Runner
	goos          string
	lookupEnv     func(string) (string, bool)
	keepAlive     time.Duration // between keepalive requests
	handshake     time.Duration // the most a handshake may take
	poll          time.Duration // between asking again for the SSH details
	exitGrace     time.Duration // for output that follows the exit status
	messagePeriod time.Duration // before a warning is shown again

	mu     sync.Mutex // guards what follows
	conn   *connection
	warned map[string]bool

	// Apart from mu: a key exchange checks the host key again at any time.
	hostMu   sync.Mutex
	hostKeys map[string][]byte // address to key, for accept_new
}

var _ core.Communicator = (*Communicator)(nil)

// Connect returns the communicator of a machine. It does not connect yet. info
// is asked again for every new connection. A config.ssh setting that vgo does
// not support is an error here.
func Connect(m core.MachineContext, info func(context.Context) (*core.SSHInfo, error)) (core.Communicator, error) {
	c, err := newCommunicator(m, info)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func newCommunicator(m core.MachineContext, info Info) (*Communicator, error) {
	c := &Communicator{
		m:    m,
		cfg:  &m.Config().SSH,
		info: info,

		runner:        process.Exec{},
		goos:          runtime.GOOS,
		lookupEnv:     os.LookupEnv,
		keepAlive:     5 * time.Second,
		handshake:     time.Minute,
		poll:          500 * time.Millisecond,
		exitGrace:     2 * time.Second,
		messagePeriod: 10 * time.Second,

		hostKeys: map[string][]byte{},
		warned:   map[string]bool{},
	}
	if err := checkSettings(c.cfg, c.goos); err != nil {
		return nil, err
	}
	return c, nil
}

// checkSettings refuses what would otherwise be silently ignored.
func checkSettings(cfg *config.SSH, goos string) error {
	unsupported := func(setting, reason string) error {
		return ErrUnsupportedSetting.With("setting", setting).With("reason", reason)
	}
	if cfg.Config.V != "" || cfg.Default.Config.V != "" {
		return unsupported("config", "vgo does not read OpenSSH configuration files for its own connections")
	}
	if cfg.VerifyHostKey.V == "always" {
		return unsupported("verify_host_key", `"always" needs a list of known hosts; use :accept_new or :never`)
	}
	if command := cfg.ProxyCommand.V; command != "" && goos == "windows" {
		if _, err := splitWindows(command); err != nil {
			return unsupported("proxy_command", err.Error())
		}
	}
	return nil
}

// Close drops the connection. The communicator connects again when used again.
func (c *Communicator) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropLocked()
	return nil
}

func (c *Communicator) dropLocked() {
	if c.conn != nil {
		c.conn.close()
		c.conn = nil
	}
}

// warnOnce shows a warning the first time.
func (c *Communicator) warnOnce(message string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.warnOnceLocked(message)
}

func (c *Communicator) warnOnceLocked(message string) {
	if !c.warned[message] {
		c.warned[message] = true
		c.m.UI().Warn(message)
	}
}

// withInterrupt returns a context that ends on the first Ctrl-C too, for a step
// that only waits.
func withInterrupt(ctx context.Context) (context.Context, context.CancelFunc) {
	interrupt := action.Interrupted(ctx)
	ctx, cancel := context.WithCancelCause(ctx)
	if interrupt != nil {
		go func() {
			select {
			case <-interrupt:
				cancel(action.ErrInterrupted)
			case <-ctx.Done():
			}
		}()
	}
	return ctx, func() { cancel(nil) }
}

// stopped returns why a wait had to end, or nil.
func stopped(ctx context.Context) error {
	select {
	case <-action.Interrupted(ctx):
		return action.ErrInterrupted
	default:
	}
	switch err := context.Cause(ctx); {
	case err == nil:
		return nil
	case errors.Is(err, action.ErrInterrupted):
		return action.ErrInterrupted
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("ssh: %w", err)
	default:
		return action.ErrInterrupted.Wrap(err)
	}
}

// expired reports whether the time limit of ctx has passed.
func expired(ctx context.Context) bool {
	limit, limited := ctx.Deadline()
	return limited && time.Until(limit) <= 0
}

// sleep waits for d, or until the context ends or vgo is interrupted.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	case <-action.Interrupted(ctx):
	}
	return stopped(ctx)
}

// permanent reports whether trying to connect again cannot help.
func permanent(err error) bool { return !errors.Is(err, ErrConnect) }

// booting reports whether a machine that is still starting may fail like this.
func booting(err error) bool {
	// As in Vagrant, a refused login is tried again: cloud-init, for one,
	// installs the key late in the boot.
	return !permanent(err) || errors.Is(err, ErrAuthentication) ||
		errors.Is(err, ErrDisconnected) || errors.Is(err, ErrNoExitStatus)
}

// Ready reports whether the machine answers now. It does not wait and does not
// retry. The error is for a machine that waiting will not help.
func (c *Communicator) Ready(ctx context.Context) (bool, error) {
	info, err := c.sshInfo(ctx)
	if err != nil || info == nil {
		return false, err
	}
	return c.ready(ctx, info)
}

// ready connects once and checks that the shell works.
func (c *Communicator) ready(ctx context.Context, info *core.SSHInfo) (bool, error) {
	conn, err := c.connectTo(ctx, info, 1)
	if err == nil {
		err = c.checkShell(ctx, conn)
	}
	switch {
	case err == nil:
		return true, nil
	case stopped(ctx) != nil:
		return false, stopped(ctx)
	case booting(err):
		return false, nil
	default:
		return false, err
	}
}

// WaitReady waits until the machine answers or ctx is done. It fails at once
// when waiting cannot help, such as when authentication is refused.
func (c *Communicator) WaitReady(ctx context.Context) error {
	ctx, cancel := withInterrupt(ctx)
	defer cancel()

	var (
		announced bool
		lastError error
		shown     = map[string]time.Time{}
	)
	// failed is what ended the waiting: Ctrl-C, or the time running out.
	failed := func(err error) error {
		if errors.Is(err, context.DeadlineExceeded) {
			return ErrNotReady.Wrap(errors.Join(err, lastError))
		}
		return err
	}
	for {
		if err := stopped(ctx); err != nil {
			return failed(err)
		}
		info, err := c.sshInfo(ctx)
		if stop := stopped(ctx); stop != nil {
			return failed(stop)
		}
		if err != nil {
			return err
		}
		if info == nil {
			if stop := sleep(ctx, c.poll); stop != nil {
				return failed(stop)
			}
			continue
		}
		if !announced {
			c.announce(info)
			announced = true
		}

		conn, err := c.connectTo(ctx, info, 1)
		if err == nil {
			err = c.checkShell(ctx, conn)
		}
		if err == nil {
			return nil
		}
		if stop := stopped(ctx); stop != nil {
			return failed(stop)
		}
		// The dialer can give up at the time limit a moment before ctx says
		// that it is over. What it says then is about the limit, not the
		// machine, so the reason of the attempt before it stays.
		if lastError != nil && expired(ctx) {
			<-ctx.Done()
			return failed(stopped(ctx))
		}
		if !booting(err) {
			return err
		}
		lastError = err
		message := "Remote connection disconnect."
		if errors.Is(err, ErrAuthentication) {
			message = "Authentication failure."
		}
		if connect, ok := errors.AsType[*connectError](err); ok {
			message = connect.short
		}
		if last, ok := shown[message]; !ok || time.Since(last) > c.messagePeriod {
			c.m.UI().Detail("Warning: " + message + " Retrying...")
			shown[message] = time.Now()
		}
		if stop := sleep(ctx, c.retryDelay()); stop != nil {
			return failed(stop)
		}
	}
}

// announce says where vgo connects to.
func (c *Communicator) announce(info *core.SSHInfo) {
	method := "private key"
	if c.cfg.Password.V != "" {
		method = "password"
	}
	c.m.UI().Detail("SSH address: " + c.address(info))
	c.m.UI().Detail("SSH username: " + c.username(info))
	c.m.UI().Detail("SSH auth method: " + method)
}

func (c *Communicator) retryDelay() time.Duration {
	return time.Duration(c.cfg.ConnectRetryDelay.V * float64(time.Second))
}

// sshInfo asks for the SSH details.
func (c *Communicator) sshInfo(ctx context.Context) (*core.SSHInfo, error) {
	return c.info(ctx)
}

// client returns a live connection, making one with the configured retries.
func (c *Communicator) client(ctx context.Context) (*connection, error) {
	ctx, cancel := withInterrupt(ctx)
	defer cancel()

	if conn := c.current(); conn != nil {
		return conn, nil
	}
	info, err := c.sshInfo(ctx)
	if err != nil {
		return nil, err
	}
	if info == nil {
		return nil, ErrNotReady
	}
	conn, err := c.connectTo(ctx, info, max(c.cfg.ConnectRetries.V, 1))
	if err != nil {
		if stop := stopped(ctx); stop != nil {
			return nil, stop
		}
		return nil, err
	}
	return conn, nil
}

// current returns the connection, if it still works.
func (c *Communicator) current() *connection {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil && !c.conn.alive() {
		c.dropLocked()
	}
	return c.conn
}

// connectTo returns the connection to info, trying up to attempts times.
func (c *Communicator) connectTo(ctx context.Context, info *core.SSHInfo, attempts int) (*connection, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.conn != nil {
		if c.conn.address == c.address(info) && c.conn.user == c.username(info) && c.conn.alive() {
			return c.conn, nil
		}
		c.dropLocked()
	}
	auth, err := c.authFor(ctx, info)
	if err != nil {
		return nil, err
	}
	defer auth.close()

	for attempt := 1; ; attempt++ {
		conn, err := c.dialLocked(ctx, info, auth.methods)
		if err == nil {
			c.conn = conn
			return conn, nil
		}
		if attempt >= attempts || permanent(err) {
			return nil, err
		}
		if stop := sleep(ctx, c.retryDelay()); stop != nil {
			return nil, stop
		}
	}
}

// checkShell runs nothing in the configured shell, which fails if the shell
// cannot be used.
func (c *Communicator) checkShell(ctx context.Context, conn *connection) error {
	result, err := c.run(ctx, conn, core.GuestCommand{})
	if err != nil {
		return err
	}
	if result.status != 0 || !result.started {
		return ErrInvalidShell
	}
	return nil
}

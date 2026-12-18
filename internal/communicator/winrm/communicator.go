// Package winrm is the communicator that reaches a Windows machine with WinRM.
// It runs PowerShell in it, also elevated, and copies files. WinRM itself, with
// NTLM and its message sealing, is spoken by github.com/masterzen/winrm.
//
// What goes over the network depends on config.winrm.transport:
//
//   - "negotiate" (the default) is HTTP with NTLM authentication. The password
//     is not sent and the messages are sealed. NTLM and its RC4 sealing are old;
//     do not count on them across a network that is not trusted.
//   - "plaintext" is HTTP with Basic authentication. NOTHING is encrypted: the
//     password, every command, its output and every file can be read by anyone
//     on the way. vgo warns.
//   - "ssl" is HTTPS with Basic authentication.
//
// It has been tested against a fake endpoint only, never against Windows.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package winrm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	winrmlib "github.com/masterzen/winrm"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

// Address is where the WinRM service of a machine is reached.
type Address struct {
	Host string
	Port int
}

func (a Address) String() string { return net.JoinHostPort(a.Host, strconv.Itoa(a.Port)) }

// Local reports whether a host name means this computer, or is not given.
func Local(host string) bool {
	if host == "" || strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Locate says where a machine is reached, or nil while it does not run. A
// machine on this computer is reached over the port that is forwarded to
// config.winrm.guest_port; only the project, never a box, can name another
// host or port.
//
// Unlike Vagrant, it does not look at config.ssh, and it does not try the
// default port of this computer when nothing is forwarded: that is where the
// WinRM service of this computer itself may listen.
func Locate(ctx context.Context, m core.MachineContext, ports core.LoopbackForwarder) (*Address, error) {
	cfg := &m.Config().WinRM
	forwarded, running, err := ports.LoopbackPort(ctx, cfg.GuestPort.V)
	if err != nil {
		return nil, fmt.Errorf("find the WinRM port of machine %q: %w", m.Name(), err)
	}
	if !running {
		return nil, nil //nolint:nilnil // not yet
	}
	host := cfg.Host.V
	at := Address{Host: host, Port: cfg.Port.Or(cfg.GuestPort.V)}
	if Local(host) {
		if host == "" {
			at.Host = "127.0.0.1"
		}
		switch {
		case forwarded != 0:
			at.Port = forwarded
		case cfg.Port.State != config.Set:
			return nil, ErrNoPort.With("guest_port", cfg.GuestPort.V)
		}
	}
	return &at, nil
}

// Communicator talks to one machine. It is safe for use by several goroutines.
type Communicator struct {
	m     core.MachineContext
	cfg   *config.WinRM
	ports core.LoopbackForwarder

	// What tests shorten.
	poll          time.Duration // between asking again for the address
	operation     time.Duration // how long one question for output is left open
	slack         time.Duration // for an answer beyond that
	grace         time.Duration // for a command to end after it was told to
	retryDelay    time.Duration
	silence       time.Duration // the longest the machine may give no answer
	messagePeriod time.Duration // before a warning is shown again

	mu     sync.Mutex // guards what follows
	client *winrmlib.Client
	at     Address
	warned bool
}

var _ core.PowerShellCommunicator = (*Communicator)(nil)

// Connect returns the communicator of a machine. It does not connect yet.
func Connect(m core.MachineContext, ports core.LoopbackForwarder) (core.Communicator, error) {
	return newCommunicator(m, ports), nil
}

func newCommunicator(m core.MachineContext, ports core.LoopbackForwarder) *Communicator {
	cfg := &m.Config().WinRM
	silence := time.Duration(cfg.Timeout.V) * time.Second
	return &Communicator{
		m: m, cfg: cfg, ports: ports,
		poll:          500 * time.Millisecond,
		operation:     min(time.Minute, silence),
		slack:         30 * time.Second,
		grace:         10 * time.Second,
		retryDelay:    time.Duration(cfg.RetryDelay.V) * time.Second,
		silence:       silence,
		messagePeriod: 10 * time.Second,
	}
}

// PowerShell marks the language of the commands.
func (c *Communicator) PowerShell() {}

// Close forgets the connection. The communicator connects again when used again.
func (c *Communicator) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.client = nil
	return nil
}

// connection returns the client for where the machine is reached now.
func (c *Communicator) connection(ctx context.Context) (*winrmlib.Client, Address, error) {
	at, err := Locate(ctx, c.m, c.ports)
	if err != nil {
		return nil, Address{}, err
	}
	if at == nil {
		return nil, Address{}, ErrNotReady
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client != nil && c.at == *at {
		return c.client, *at, nil
	}
	transport := c.cfg.Transport.V
	https := transport == config.TransportSSL
	endpoint := winrmlib.NewEndpoint(at.Host, at.Port, https, https && !c.cfg.SSLPeerVerification.V,
		nil, nil, nil, c.operation+c.slack)
	params := winrmlib.NewParameters(
		fmt.Sprintf("PT%dS", max(1, int(c.operation/time.Second))), "en-US", envelopeSize)
	address, silence := at.String(), c.silence
	params.TransportDecorator = func() winrmlib.Transporter {
		return newTransport(transport, address, silence)
	}
	client, err := winrmlib.NewClientWithParameters(endpoint, c.cfg.Username.V, c.cfg.Password.V, params)
	if err != nil {
		return nil, Address{}, ErrConnect.With("address", address).Wrap(err)
	}
	c.client, c.at = client, *at
	c.warnLocked(*at)
	return client, *at, nil
}

// warnLocked says once what is not protected. c.mu is held.
func (c *Communicator) warnLocked(at Address) {
	if c.warned {
		return
	}
	switch {
	case c.cfg.Transport.V == config.TransportPlaintext:
		c.warned = true
		c.m.UI().Warn(fmt.Sprintf("WinRM with the transport \"plaintext\" encrypts nothing: the user name, the\n"+
			"password, every command, its output and every file go to %s\n"+
			"in clear text. Use the transport \"negotiate\" or \"ssl\" if others can see the\n"+
			"traffic.", at))
	case c.cfg.Transport.V == config.TransportSSL && !c.cfg.SSLPeerVerification.V:
		c.warned = true
		c.m.UI().Warn(fmt.Sprintf("The certificate of %s is not checked (winrm.ssl_peer_verification\n"+
			"is false), so another computer could answer in its place and read the password.", at))
	}
}

// retryable reports whether a machine that is still starting may fail like this.
func retryable(err error) bool {
	for _, target := range []error{ErrConnect, ErrAuthentication, ErrDisconnected, ErrFault, ErrSilent, ErrNotReady} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// probe runs "hostname", as Vagrant does, to see whether commands run.
func (c *Communicator) probe(ctx context.Context) error {
	status, err := c.run(ctx, execution{line: "hostname", tries: 1})
	if err != nil {
		return err
	}
	if status != 0 {
		return ErrFault.With("reason", fmt.Sprintf("\"hostname\" ended with status %d", status))
	}
	return nil
}

// Ready reports whether the machine answers now. It does not wait and does not
// retry. The error is for a machine that waiting will not help.
func (c *Communicator) Ready(ctx context.Context) (bool, error) {
	ctx, cancel := withInterrupt(ctx)
	defer cancel()
	err := c.probe(ctx)
	switch {
	case err == nil:
		return true, nil
	case stopped(ctx) != nil:
		return false, stopped(ctx)
	case retryable(err):
		return false, nil
	}
	return false, err
}

// WaitReady waits until the machine answers or ctx is done. A refused login is
// waited out, because a starting system may not have set up WinRM yet.
func (c *Communicator) WaitReady(ctx context.Context) error {
	ctx, cancel := withInterrupt(ctx)
	defer cancel()

	var (
		announced bool
		lastError error
		shown     = map[string]time.Time{}
	)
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
		at, err := Locate(ctx, c.m, c.ports)
		if stop := stopped(ctx); stop != nil {
			return failed(stop)
		}
		if err != nil {
			return err
		}
		if at == nil {
			if stop := sleep(ctx, c.poll); stop != nil {
				return failed(stop)
			}
			continue
		}
		if !announced {
			c.announce(*at)
			announced = true
		}

		err = c.probe(ctx)
		if err == nil {
			return nil
		}
		if stop := stopped(ctx); stop != nil {
			return failed(stop)
		}
		if !retryable(err) {
			return err
		}
		lastError = err
		// A connection that failed is not used again.
		if closing := c.Close(); closing != nil {
			return closing
		}
		message := "Remote connection disconnect."
		switch {
		case errors.Is(err, ErrAuthentication):
			message = "Authentication failure."
		case errors.Is(err, ErrConnect):
			message = "The machine does not answer yet."
		case errors.Is(err, ErrFault):
			message = err.Error()
		}
		if last, ok := shown[message]; !ok || time.Since(last) > c.messagePeriod {
			c.m.UI().Detail("Warning: " + message + " Retrying...")
			shown[message] = time.Now()
		}
		if stop := sleep(ctx, c.retryDelay); stop != nil {
			return failed(stop)
		}
	}
}

// announce says where vgo connects to, and how.
func (c *Communicator) announce(at Address) {
	u := c.m.UI()
	u.Detail("WinRM address: " + at.String())
	u.Detail("WinRM username: " + c.cfg.Username.V)
	u.Detail("WinRM execution_time_limit: " + c.cfg.ExecutionTimeLimit.V)
	security := c.cfg.Transport.V
	switch security {
	case config.TransportNegotiate:
		security += " (NTLM, sealed messages over HTTP)"
	case config.TransportPlaintext:
		security += " (Basic over HTTP, NOT encrypted)"
	case config.TransportSSL:
		security += " (Basic over HTTPS)"
	}
	u.Detail("WinRM transport: " + security)
}

// withInterrupt returns a context that ends on the first Ctrl-C too.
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
		return fmt.Errorf("winrm: %w", err)
	default:
		return action.ErrInterrupted.Wrap(err)
	}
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

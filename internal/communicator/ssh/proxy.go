// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package ssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/NoobforAl/vgo/internal/process"
)

// expandProxy puts %h, %p, %r and %% into a proxy command.
func (c *Communicator) expandProxy(address, user string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", fmt.Errorf("proxy command: %w", err)
	}
	if c.cfg.RemoteUser.V != "" {
		user = c.cfg.RemoteUser.V
	}
	// These reach a shell, so nothing that a shell reads specially.
	for _, value := range []string{host, user} {
		if strings.ContainsAny(value, " \t\r\n\"'`$&|;<>()\\%^") {
			return "", fmt.Errorf("proxy command: %q cannot be put into the command", value)
		}
	}
	return strings.NewReplacer("%%", "%", "%h", host, "%p", port, "%r", user).Replace(c.cfg.ProxyCommand.V), nil
}

// splitWindows splits a command line on spaces outside double quotes. vgo runs
// the program itself on Windows, because cmd.exe cannot be given a quoted
// command line reliably, so what needs a shell is refused.
func splitWindows(command string) ([]string, error) {
	var (
		args   []string
		word   strings.Builder
		quoted bool
		inWord bool
	)
	for _, r := range command {
		switch {
		case r == '"':
			quoted, inWord = !quoted, true
		case !quoted && (r == ' ' || r == '\t'):
			if inWord {
				args = append(args, word.String())
				word.Reset()
				inWord = false
			}
		case !quoted && strings.ContainsRune("|&<>^", r):
			return nil, fmt.Errorf("on Windows the command is run without a shell, so %q cannot be used", r)
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quoted {
		return nil, errors.New("the command has a quote that is not closed")
	}
	if inWord {
		args = append(args, word.String())
	}
	if len(args) == 0 {
		return nil, errors.New("the command is empty")
	}
	return args, nil
}

// startProxy runs the proxy command and returns its input and output as a
// connection.
func (c *Communicator) startProxy(ctx context.Context, address, user string) (net.Conn, error) {
	unusable := func(err error) error {
		return ErrUnsupportedSetting.With("setting", "proxy_command").With("reason", err.Error())
	}
	line, err := c.expandProxy(address, user)
	if err != nil {
		return nil, unusable(err)
	}
	command := process.Command{Path: "/bin/sh", Args: []string{"-c", line}, Shield: true}
	if c.goos == "windows" {
		args, err := splitWindows(line)
		if err != nil {
			return nil, unusable(err)
		}
		command.Path, command.Args = args[0], args[1:]
	}

	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	stderr := &tail{limit: 1024}
	command.Stdin, command.Stdout, command.Stderr = inRead, outWrite, stderr

	// The program lives as long as the connection, not as long as ctx.
	life, kill := context.WithCancel(context.WithoutCancel(ctx))
	go func() {
		result, err := c.runner.Run(life, command)
		if err == nil {
			err = fmt.Errorf("the proxy command ended with status %d: %s: %w",
				result.ExitCode, strings.TrimSpace(stderr.String()), io.EOF)
		}
		outWrite.CloseWithError(err)
		inRead.CloseWithError(err)
	}()
	return &proxyConn{Reader: outRead, Writer: inWrite, r: outRead, w: inWrite, kill: kill, address: proxyAddr(address)}, nil
}

// proxyConn is the connection a proxy command carries. It reads and writes
// through the pipes themselves.
type proxyConn struct {
	io.Reader
	io.Writer

	r       *io.PipeReader
	w       *io.PipeWriter
	kill    context.CancelFunc
	once    sync.Once
	address proxyAddr
}

func (p *proxyConn) Close() error {
	p.once.Do(func() {
		p.kill()
		// Closing a pipe cannot fail.
		_ = p.w.Close()
		_ = p.r.Close()
	})
	return nil
}

func (p *proxyConn) LocalAddr() net.Addr              { return p.address }
func (p *proxyConn) RemoteAddr() net.Addr             { return p.address }
func (p *proxyConn) SetDeadline(time.Time) error      { return errors.ErrUnsupported }
func (p *proxyConn) SetReadDeadline(time.Time) error  { return errors.ErrUnsupported }
func (p *proxyConn) SetWriteDeadline(time.Time) error { return errors.ErrUnsupported }

type proxyAddr string

func (proxyAddr) Network() string  { return "proxy" }
func (a proxyAddr) String() string { return string(a) }

// tail keeps the last bytes written to it.
type tail struct {
	limit int
	mu    sync.Mutex
	data  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, p...)
	if len(t.data) > t.limit {
		t.data = t.data[len(t.data)-t.limit:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.data)
}

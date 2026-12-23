// Package pluginhost starts a plugin and talks to it. What the plugin provides
// is offered through the interfaces of pkg/sdk, and what it asks of vgo is
// answered by the sdk.Env and sdk.Machine the caller passes in.
//
// A plugin is a program of the user's choice and runs with the user's rights.
package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

const (
	describeTimeout = 15 * time.Second
	exitWait        = 5 * time.Second
	// maxLine bounds what is kept of one line of a plugin's standard error.
	maxLine = 64 << 10
)

// Errors to compare with errors.Is.
var (
	ErrStart = apperr.New("plugin_start_failed",
		"The plugin %{path} could not be used: %{reason}")
	ErrProtocol = apperr.New("plugin_protocol_mismatch",
		"The plugin %{path} speaks protocol %{theirs} and this vgo speaks %{ours}.\n"+
			"Build the plugin again with the pkg/sdk of this vgo.")
)

// Options says which plugin to start.
type Options struct {
	Path string
	// Log receives each line the plugin writes to standard error, which is
	// also where its standard output goes. Nil discards them.
	Log func(line string)
}

// Client is one running plugin. Close it.
type Client struct {
	peer        *pluginproto.Peer
	description pluginproto.Description
	stop        func() error // ends the process

	mu       sync.Mutex
	next     uint64
	env      sdk.Env
	machines map[uint64]sdk.Machine
}

// Start runs the plugin and asks what it is.
func Start(ctx context.Context, o Options) (*Client, error) {
	fail := func(err error) error { return ErrStart.With("path", o.Path).With("reason", err.Error()) }

	// Not ended with ctx: Close asks the plugin to leave, and kills it only
	// if it does not.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), o.Path) // #nosec G204 -- the plugin the user installed or asked to install
	cmd.Env = append(os.Environ(), pluginproto.CookieEnv+"="+pluginproto.Cookie)
	cmd.WaitDelay = exitWait
	said := &lines{log: o.Log}
	cmd.Stderr = said
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, fail(err)
	}
	// A pipe of its own, so that Wait does not close it while it is read.
	out, theirs, err := os.Pipe()
	if err != nil {
		return nil, fail(err)
	}
	cmd.Stdout = theirs
	startErr := cmd.Start()
	closeErr := theirs.Close()
	if startErr != nil {
		return nil, fail(errors.Join(startErr, out.Close()))
	}

	stop := func() error {
		// End of input asks the plugin to leave.
		inErr := in.Close()
		exited := make(chan error, 1)
		go func() { exited <- cmd.Wait() }()
		var waitErr error
		select {
		case waitErr = <-exited:
		case <-time.After(exitWait):
			killErr := cmd.Process.Kill()
			waitErr = errors.Join(killErr, <-exited)
		}
		said.flush()
		if errors.Is(inErr, os.ErrClosed) {
			inErr = nil
		}
		return errors.Join(inErr, waitErr, out.Close())
	}
	if closeErr != nil {
		return nil, fail(errors.Join(closeErr, stop()))
	}

	c, err := connect(ctx, o.Path, out, in, stop)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// connect asks a plugin that is listening what it is. It calls stop if that
// fails.
func connect(ctx context.Context, path string, r io.Reader, w io.Writer, stop func() error) (*Client, error) {
	c := &Client{stop: stop, machines: make(map[uint64]sdk.Machine)}
	c.peer = pluginproto.NewPeer(ctx, r, w, c.handle)

	limited, cancel := context.WithTimeout(ctx, describeTimeout)
	defer cancel()
	err := c.peer.Call(limited, pluginproto.MethodDescribe, nil, &c.description)
	if err == nil && !pluginproto.Supported(c.description.Protocol) {
		return nil, errors.Join(ErrProtocol.With("path", path).
			With("theirs", c.description.Protocol).With("ours", pluginproto.Spoken), c.Close())
	}
	if err == nil {
		return c, nil
	}
	reason := err.Error()
	switch {
	case ctx.Err() != nil:
		return nil, errors.Join(ctx.Err(), c.Close())
	case limited.Err() != nil:
		reason = "it did not answer in time; is it a vgo plugin?"
	case errors.Is(err, pluginproto.ErrClosed):
		reason = "it ended without answering; is it a vgo plugin?"
	}
	// What stopping says adds nothing to why it could not be used.
	_ = c.Close()
	return nil, ErrStart.With("path", path).With("reason", reason)
}

// Done is closed when the plugin is gone.
func (c *Client) Done() <-chan struct{} { return c.peer.Done() }

// Description says what the plugin provides.
func (c *Client) Description() pluginproto.Description { return c.description }

// Close ends the plugin.
func (c *Client) Close() error {
	if c.stop == nil {
		return nil
	}
	stop := c.stop
	c.stop = nil
	if err := stop(); err != nil {
		return fmt.Errorf("end the plugin: %w", err)
	}
	return nil
}

// RunCommand runs a command of the plugin and returns its exit status.
func (c *Client) RunCommand(ctx context.Context, env sdk.Env, name string, args []string) (int, error) {
	c.mu.Lock()
	c.env = env
	c.mu.Unlock()
	var result pluginproto.StatusResult
	err := c.peer.Call(ctx, pluginproto.MethodRun,
		pluginproto.RunParams{Command: name, Args: args, ProjectDir: env.ProjectDir()}, &result)
	if err != nil {
		return 1, err //nolint:wrapcheck // the caller names the plugin
	}
	return result.Status, nil
}

// register gives a machine a number the plugin can use.
func (c *Client) register(m sdk.Machine) pluginproto.Machine {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	c.machines[c.next] = m
	return pluginproto.Machine{Handle: c.next, Name: m.Name(), Provider: m.Provider()}
}

// forget takes the number of a machine back.
func (c *Client) forget(handle uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.machines, handle)
}

func (c *Client) machine(handle uint64) (sdk.Machine, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.machines[handle]
	if !ok {
		return nil, fmt.Errorf("there is no machine %d", handle)
	}
	return m, nil
}

func read[T any](data json.RawMessage) (T, error) {
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return v, fmt.Errorf("read the call of the plugin: %w", err)
	}
	return v, nil
}

// handle answers what a plugin asks of vgo.
func (c *Client) handle(ctx context.Context, method string, data json.RawMessage) (any, error) {
	c.mu.Lock()
	env := c.env
	c.mu.Unlock()

	switch method {
	case pluginproto.MethodOutput, pluginproto.MethodError:
		p, err := read[pluginproto.TextParams](data)
		if err != nil {
			return nil, err
		}
		if p.Handle != 0 {
			m, err := c.machine(p.Handle)
			if err != nil {
				return nil, err
			}
			m.Output(p.Text)
			return nil, nil
		}
		if env == nil {
			return nil, errors.New("there is no command to write for")
		}
		if method == pluginproto.MethodError {
			env.Error(p.Text)
		} else {
			env.Output(p.Text)
		}
		return nil, nil

	case pluginproto.MethodMachines:
		if env == nil {
			return nil, errors.New("only a command can list the machines")
		}
		machines, err := env.Machines(ctx)
		if err != nil {
			return nil, err //nolint:wrapcheck // already a message for the user
		}
		result := pluginproto.MachinesResult{}
		for _, m := range machines {
			result.Machines = append(result.Machines, c.register(m))
		}
		return result, nil

	case pluginproto.MethodExecute:
		p, err := read[pluginproto.ExecuteParams](data)
		if err != nil {
			return nil, err
		}
		m, err := c.machine(p.Handle)
		if err != nil {
			return nil, err
		}
		status, err := m.Execute(ctx, sdk.GuestCommand{
			Line: p.Line, Sudo: p.Sudo,
			Stdout: &stream{ctx: ctx, peer: c.peer, id: p.Stream},
			Stderr: &stream{ctx: ctx, peer: c.peer, id: p.Stream, stderr: true},
		})
		if err != nil {
			return nil, err //nolint:wrapcheck // the machine says what failed
		}
		return pluginproto.StatusResult{Status: status}, nil

	case pluginproto.MethodUpload:
		p, err := read[pluginproto.UploadParams](data)
		if err != nil {
			return nil, err
		}
		m, err := c.machine(p.Handle)
		if err != nil {
			return nil, err
		}
		return nil, m.Upload(ctx, p.From, p.To) //nolint:wrapcheck // the machine says what failed

	case pluginproto.MethodCreated:
		p, err := read[pluginproto.CreatedParams](data)
		if err != nil {
			return nil, err
		}
		m, err := c.machine(p.Handle)
		if err != nil {
			return nil, err
		}
		made, ok := m.(providerMachine)
		if !ok {
			return nil, errors.New("only a provider can create a machine")
		}
		return nil, made.Created(ctx, p.ID) //nolint:wrapcheck // the machine says what failed
	}
	return nil, fmt.Errorf("vgo does not know the call %q", method)
}

// stream sends the output of a guest command to the plugin.
type stream struct {
	ctx    context.Context //nolint:containedctx // Write has no context of its own
	peer   *pluginproto.Peer
	id     uint64
	stderr bool
}

func (s *stream) Write(p []byte) (int, error) {
	const chunk = 256 << 10
	for sent := 0; sent < len(p); sent += chunk {
		part := p[sent:min(sent+chunk, len(p))]
		err := s.peer.Call(s.ctx, pluginproto.MethodStream,
			pluginproto.StreamParams{Stream: s.id, Stderr: s.stderr, Data: part}, nil)
		if err != nil {
			return sent, fmt.Errorf("pass the output to the plugin: %w", err)
		}
	}
	return len(p), nil
}

// lines splits what is written into lines for a log function.
type lines struct {
	log func(string)

	mu   sync.Mutex
	rest []byte
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rest = append(l.rest, p...)
	for {
		line, rest, found := bytes.Cut(l.rest, []byte("\n"))
		if !found {
			break
		}
		l.emit(line)
		l.rest = rest
	}
	if len(l.rest) > maxLine {
		l.emit(l.rest)
		l.rest = nil
	}
	return len(p), nil
}

func (l *lines) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.rest) > 0 {
		l.emit(l.rest)
		l.rest = nil
	}
}

func (l *lines) emit(line []byte) {
	if l.log != nil {
		l.log(strings.TrimSuffix(string(line), "\r"))
	}
}

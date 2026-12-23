// Package pluginproto is how vgo and a plugin talk: JSON-RPC 2.0, one message
// per line, over the standard input and output of the plugin. Either side may
// call the other, also while a call of the other is being answered. The
// messages and their answers are handled by github.com/sourcegraph/jsonrpc2.
package pluginproto

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sourcegraph/jsonrpc2"
)

// maxMessage bounds one line, so that a broken peer cannot take all the memory.
const maxMessage = 16 << 20

// cancelGrace is how long a cancelled call waits for the other side to end it.
const cancelGrace = 5 * time.Second

// methodCancel tells the other side to stop answering a call, as the Language
// Server Protocol does over JSON-RPC.
const methodCancel = "$/cancelRequest"

type cancelParams struct {
	ID jsonrpc2.ID `json:"id"`
}

// ErrClosed reports that the other side is gone.
var ErrClosed = errors.New("the plugin connection is closed")

// ErrUnanswered reports a call that was cancelled and that the other side went
// on with all the same.
var ErrUnanswered = errors.New("the plugin did not stop when it was told to")

// RemoteError is an error the other side answered with.
type RemoteError struct{ Message string }

func (e *RemoteError) Error() string { return e.Message }

// Handler answers the calls of the other side. It may run in several goroutines.
type Handler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// Peer is one end of a connection.
type Peer struct {
	handler Handler
	conn    *jsonrpc2.Conn
	next    atomic.Uint64

	// base is the context the handlers' own come from.
	base      context.Context //nolint:containedctx // handlers start after NewPeer returns
	cancelAll context.CancelFunc

	mu      sync.Mutex
	running map[jsonrpc2.ID]context.CancelFunc
	broken  error // why reading stopped
	done    chan struct{}
	grace   time.Duration

	handlers sync.WaitGroup
}

// NewPeer reads from r until it ends and writes to w. The context of a handler
// comes from ctx, and ends also when the caller cancels its call or the
// connection closes.
func NewPeer(ctx context.Context, r io.Reader, w io.Writer, handler Handler) *Peer {
	base, cancelAll := context.WithCancel(ctx)
	p := &Peer{
		base: base, cancelAll: cancelAll,
		handler: handler,
		running: make(map[jsonrpc2.ID]context.CancelFunc),
		done:    make(chan struct{}),
		grace:   cancelGrace,
	}
	stream := jsonrpc2.NewBufferedStream(pipes{r, w}, codec{p})
	// What goes wrong is reported by Err and by the calls, not logged.
	p.conn = jsonrpc2.NewConn(base, stream, p, jsonrpc2.SetLogger(quiet{}))
	go func() {
		<-p.conn.DisconnectNotify()
		p.cancelAll()
		close(p.done)
	}()
	return p
}

// quiet drops what the library would log.
type quiet struct{}

// Printf does nothing.
func (quiet) Printf(string, ...any) {}

// pipes are the two directions of a connection. Who made them closes them.
type pipes struct {
	io.Reader
	io.Writer
}

// Close does nothing.
func (pipes) Close() error { return nil }

// codec writes one message per line and bounds what is read.
type codec struct{ p *Peer }

// WriteObject writes a message and ends its line.
func (codec) WriteObject(w io.Writer, message any) error {
	line, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("encode a message: %w", err)
	}
	if len(line) >= maxMessage {
		return fmt.Errorf("the message of %d bytes is larger than the protocol allows", len(line))
	}
	if _, err := w.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("send a message: %w", err)
	}
	return nil
}

// ReadObject reads one line. Why it could not is kept for Err.
func (c codec) ReadObject(r *bufio.Reader, message any) error {
	line, err := readLine(r)
	if err == nil {
		if err = json.Unmarshal(line, message); err != nil {
			err = fmt.Errorf("the other side sent what is not a message: %w", err)
		}
	}
	if err != nil {
		c.p.mu.Lock()
		c.p.broken = err
		c.p.mu.Unlock()
	}
	return err
}

func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > maxMessage {
			return nil, errors.New("the other side sent a message that is too large")
		}
		line = append(line, part...)
		switch {
		case err == nil:
			return line, nil
		case errors.Is(err, bufio.ErrBufferFull):
		case errors.Is(err, io.EOF) && len(line) == 0:
			return nil, io.EOF
		default:
			return nil, fmt.Errorf("read a message: %w", err)
		}
	}
}

// Done is closed when the connection has ended.
func (p *Peer) Done() <-chan struct{} { return p.done }

// Wait returns when every handler that was started has returned.
func (p *Peer) Wait() { p.handlers.Wait() }

// Err says why the connection ended, or nil while it is open. An end of input
// is ErrClosed itself.
func (p *Peer) Err() error {
	select {
	case <-p.done:
	default:
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.broken == nil || errors.Is(p.broken, io.EOF) {
		return ErrClosed
	}
	return fmt.Errorf("%w: %w", ErrClosed, p.broken)
}

// Call asks the other side for method and stores the answer in result, which may
// be nil. When ctx ends the other side is told to stop. The error then matches
// ErrUnanswered if it did not within a grace time.
func (p *Peer) Call(ctx context.Context, method string, params, result any) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("call %s: %w", method, err)
	}
	// Sending and waiting do not end with ctx: the other side is told first.
	free := context.WithoutCancel(ctx)
	id := jsonrpc2.ID{Num: p.next.Add(1)}
	waiter, err := p.conn.DispatchCall(free, method, params, jsonrpc2.PickID(id))
	if err != nil {
		return p.failed(method, err)
	}
	waiting, stop := context.WithCancel(free)
	defer stop()
	answered := make(chan error, 1)
	go func() { answered <- waiter.Wait(waiting, result) }()

	select {
	case err := <-answered:
		return p.failed(method, err)
	case <-ctx.Done():
	}
	// A failure to send shows as a closed connection, which ends the wait too.
	_ = p.conn.Notify(free, methodCancel, cancelParams{ID: id})
	timer := time.NewTimer(p.grace)
	defer timer.Stop()
	select {
	case late := <-answered:
		_ = late // the call is given up, so what it came to changes nothing
	case <-timer.C:
		return fmt.Errorf("call %s: %w: %w", method, ctx.Err(), ErrUnanswered)
	}
	return fmt.Errorf("call %s: %w", method, ctx.Err())
}

// failed turns what the library says about a call into the errors of this
// package.
func (p *Peer) failed(method string, err error) error {
	var remote *jsonrpc2.Error
	var badType *json.UnmarshalTypeError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &remote):
		return &RemoteError{Message: remote.Message}
	case errors.As(err, &badType):
		return fmt.Errorf("decode the answer to %s: %w", method, err)
	}
	select {
	case <-p.done:
		return p.Err()
	default:
		return fmt.Errorf("%w: %w", ErrClosed, err)
	}
}

// Handle starts the answer to a call of the other side. It runs in the reading
// goroutine, so that a cancel cannot arrive before its call is known.
func (p *Peer) Handle(_ context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) {
	if req.Notif {
		var params cancelParams
		if req.Method != methodCancel || req.Params == nil || json.Unmarshal(*req.Params, &params) != nil {
			return
		}
		p.mu.Lock()
		cancel := p.running[params.ID]
		p.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return
	}
	ctx, cancel := context.WithCancel(p.base)
	p.mu.Lock()
	p.running[req.ID] = cancel
	p.mu.Unlock()
	p.handlers.Add(1)
	go p.answer(ctx, cancel, conn, req) //nolint:contextcheck // ctx comes from the one NewPeer was given
}

func (p *Peer) answer(ctx context.Context, cancel context.CancelFunc, conn *jsonrpc2.Conn, req *jsonrpc2.Request) {
	defer p.handlers.Done()
	defer func() {
		cancel()
		p.mu.Lock()
		delete(p.running, req.ID)
		p.mu.Unlock()
	}()

	result, err := p.handle(ctx, req)
	var data []byte
	if err == nil {
		data, err = json.Marshal(result)
	}
	// The answer is sent also when the call was cancelled: the caller waits
	// for it. A failure to send shows as a closed connection at the next call.
	free := context.WithoutCancel(ctx)
	if err != nil {
		message := err.Error()
		if message == "" {
			message = "failed without saying why"
		}
		_ = conn.ReplyWithError(free, req.ID, &jsonrpc2.Error{Code: jsonrpc2.CodeInternalError, Message: message})
		return
	}
	_ = conn.Reply(free, req.ID, json.RawMessage(data))
}

// handle keeps a panic of one call from ending the process.
func (p *Peer) handle(ctx context.Context, req *jsonrpc2.Request) (result any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic in %s: %v", req.Method, r)
		}
	}()
	var params json.RawMessage
	if req.Params != nil {
		params = *req.Params
	}
	return p.handler(ctx, req.Method, params)
}

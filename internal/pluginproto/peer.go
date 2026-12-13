// Package pluginproto is how vgo and a plugin talk: JSON messages, one per line,
// over the standard input and output of the plugin. Either side may call the
// other, also while a call of the other is being answered.
package pluginproto

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// maxMessage bounds one line, so that a broken peer cannot take all the memory.
const maxMessage = 16 << 20

// cancelGrace is how long a cancelled call waits for the other side to end it.
const cancelGrace = 5 * time.Second

// The kinds of message.
const (
	kindCall   = "call"
	kindReply  = "reply"
	kindCancel = "cancel"
)

// ErrClosed reports that the other side is gone.
var ErrClosed = errors.New("the plugin connection is closed")

// RemoteError is an error the other side answered with.
type RemoteError struct{ Message string }

func (e *RemoteError) Error() string { return e.Message }

type message struct {
	ID     uint64          `json:"id"`
	Kind   string          `json:"kind"`
	Method string          `json:"method,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// Handler answers the calls of the other side. It may run in several goroutines.
type Handler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// Peer is one end of a connection.
type Peer struct {
	handler Handler

	writing sync.Mutex
	w       io.Writer

	mu      sync.Mutex
	next    uint64
	pending map[uint64]chan message
	running map[uint64]context.CancelFunc
	err     error // why the connection ended
	done    chan struct{}
	grace   time.Duration

	handlers sync.WaitGroup
}

// NewPeer reads from r until it ends and writes to w. The context of a handler
// comes from ctx, and ends also when the caller cancels its call or the
// connection closes.
func NewPeer(ctx context.Context, r io.Reader, w io.Writer, handler Handler) *Peer {
	p := &Peer{
		handler: handler,
		w:       w,
		pending: make(map[uint64]chan message),
		running: make(map[uint64]context.CancelFunc),
		done:    make(chan struct{}),
		grace:   cancelGrace,
	}
	go p.read(ctx, r)
	return p
}

// Done is closed when the connection has ended.
func (p *Peer) Done() <-chan struct{} { return p.done }

// Wait returns when every handler that was started has returned.
func (p *Peer) Wait() { p.handlers.Wait() }

// Err says why the connection ended, or nil while it is open.
func (p *Peer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// Call asks the other side for method and stores the answer in result, which may
// be nil. When ctx ends the other side is told to stop.
func (p *Peer) Call(ctx context.Context, method string, params, result any) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("call %s: %w", method, err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("encode the call %s: %w", method, err)
	}

	answer := make(chan message, 1)
	p.mu.Lock()
	if p.err != nil {
		defer p.mu.Unlock()
		return p.err
	}
	p.next++
	id := p.next
	p.pending[id] = answer
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
	}()

	if err := p.send(message{ID: id, Kind: kindCall, Method: method, Data: data}); err != nil {
		return err
	}

	select {
	case m := <-answer:
		return decode(method, m, result)
	case <-p.done:
		// The answer may have arrived just before the end.
		select {
		case m := <-answer:
			return decode(method, m, result)
		default:
			return p.Err()
		}
	case <-ctx.Done():
	}

	// A failure to send shows as a closed connection, which ends the wait too.
	_ = p.send(message{ID: id, Kind: kindCancel})
	timer := time.NewTimer(p.grace)
	defer timer.Stop()
	select {
	case <-answer:
	case <-p.done:
	case <-timer.C:
	}
	return fmt.Errorf("call %s: %w", method, ctx.Err())
}

func decode(method string, m message, result any) error {
	if m.Error != "" {
		return &RemoteError{Message: m.Error}
	}
	if result == nil || len(m.Data) == 0 {
		return nil
	}
	if err := json.Unmarshal(m.Data, result); err != nil {
		return fmt.Errorf("decode the answer to %s: %w", method, err)
	}
	return nil
}

func (p *Peer) send(m message) error {
	line, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode a message: %w", err)
	}
	if len(line) >= maxMessage {
		return fmt.Errorf("the message of %d bytes is larger than the protocol allows", len(line))
	}
	p.writing.Lock()
	defer p.writing.Unlock()
	if _, err := p.w.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("%w: %w", ErrClosed, err)
	}
	return nil
}

func (p *Peer) read(base context.Context, r io.Reader) {
	lines := bufio.NewScanner(r)
	lines.Buffer(make([]byte, 64<<10), maxMessage)
	ctx, cancel := context.WithCancel(base)
	var failure error
	for failure == nil && lines.Scan() {
		var m message
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			failure = fmt.Errorf("%w: the other side sent what is not a message: %w", ErrClosed, err)
			break
		}
		failure = p.receive(ctx, m)
	}
	if failure == nil {
		failure = ErrClosed
		if err := lines.Err(); err != nil {
			failure = fmt.Errorf("%w: %w", ErrClosed, err)
		}
	}
	p.mu.Lock()
	p.err = failure
	p.mu.Unlock()
	cancel()
	close(p.done)
}

// receive acts on one message. An error ends the connection.
func (p *Peer) receive(base context.Context, m message) error {
	switch m.Kind {
	case kindCall:
		ctx, cancel := context.WithCancel(base)
		p.mu.Lock()
		p.running[m.ID] = cancel
		p.mu.Unlock()
		p.handlers.Add(1)
		go p.answer(ctx, cancel, m)
	case kindReply:
		p.mu.Lock()
		answer := p.pending[m.ID]
		delete(p.pending, m.ID)
		p.mu.Unlock()
		// Nobody waits for the answer of a call that was given up.
		if answer != nil {
			answer <- m
		}
	case kindCancel:
		p.mu.Lock()
		cancel := p.running[m.ID]
		p.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	default:
		return fmt.Errorf("%w: the other side sent a message of kind %q", ErrClosed, m.Kind)
	}
	return nil
}

func (p *Peer) answer(ctx context.Context, cancel context.CancelFunc, call message) {
	defer p.handlers.Done()
	defer func() {
		cancel()
		p.mu.Lock()
		delete(p.running, call.ID)
		p.mu.Unlock()
	}()

	reply := message{ID: call.ID, Kind: kindReply}
	result, err := p.handle(ctx, call)
	if err == nil {
		reply.Data, err = json.Marshal(result)
	}
	if err != nil {
		reply.Data, reply.Error = nil, err.Error()
		if reply.Error == "" {
			reply.Error = "failed without saying why"
		}
	}
	// A failure to send shows as a closed connection at the next call.
	_ = p.send(reply)
}

// handle keeps a panic of one call from ending the process.
func (p *Peer) handle(ctx context.Context, call message) (result any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic in %s: %v", call.Method, r)
		}
	}()
	return p.handler(ctx, call.Method, call.Data)
}

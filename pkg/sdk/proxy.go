package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/NoobforAl/vgo/internal/pluginproto"
)

func bytesReader(data json.RawMessage) io.Reader { return bytes.NewReader(data) }

// plain turns the numbers of the decoder into int64 or float64.
func plain(v any) any {
	switch v := v.(type) {
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
		if f, err := v.Float64(); err == nil {
			return f
		}
		return v.String()
	case []any:
		for i := range v {
			v[i] = plain(v[i])
		}
	case map[string]any:
		for k := range v {
			v[k] = plain(v[k])
		}
	}
	return v
}

// env is the Env of a running command, answered by vgo.
type env struct {
	s   *server
	ctx context.Context //nolint:containedctx // Output has no context of its own
	dir string
}

var _ Env = (*env)(nil)

// say shows a line to the user. A line that cannot be sent has nowhere else to
// go: the connection to vgo is gone.
func (e *env) say(method, text string) {
	_ = e.s.peer.Call(context.WithoutCancel(e.ctx), method, pluginproto.TextParams{Text: text}, nil)
}

func (e *env) Output(msg string)  { e.say(pluginproto.MethodOutput, msg) }
func (e *env) Error(msg string)   { e.say(pluginproto.MethodError, msg) }
func (e *env) ProjectDir() string { return e.dir }

func (e *env) Machines(ctx context.Context) ([]Machine, error) {
	var result pluginproto.MachinesResult
	if err := e.s.peer.Call(ctx, pluginproto.MethodMachines, nil, &result); err != nil {
		return nil, fmt.Errorf("list the machines: %w", err)
	}
	machines := make([]Machine, 0, len(result.Machines))
	for _, m := range result.Machines {
		machines = append(machines, e.s.machine(ctx, m))
	}
	return machines, nil
}

// machine is a Machine answered by vgo.
type machine struct {
	s    *server
	ctx  context.Context //nolint:containedctx // Output has no context of its own
	wire pluginproto.Machine
}

func (s *server) machine(ctx context.Context, m pluginproto.Machine) *machine {
	return &machine{s: s, ctx: ctx, wire: m}
}

func (m *machine) Name() string     { return m.wire.Name }
func (m *machine) Provider() string { return m.wire.Provider }

func (m *machine) Output(msg string) {
	// As in env.say, a lost line has nowhere else to go.
	_ = m.s.peer.Call(context.WithoutCancel(m.ctx), pluginproto.MethodOutput,
		pluginproto.TextParams{Handle: m.wire.Handle, Text: msg}, nil)
}

func (m *machine) Execute(ctx context.Context, c GuestCommand) (int, error) {
	m.s.mu.Lock()
	m.s.next++
	id := m.s.next
	m.s.streams[id] = c
	m.s.mu.Unlock()
	defer func() {
		m.s.mu.Lock()
		delete(m.s.streams, id)
		m.s.mu.Unlock()
	}()

	var result pluginproto.StatusResult
	err := m.s.peer.Call(ctx, pluginproto.MethodExecute,
		pluginproto.ExecuteParams{Handle: m.wire.Handle, Line: c.Line, Sudo: c.Sudo, Stream: id}, &result)
	if err != nil {
		return 0, err //nolint:wrapcheck // vgo says what failed
	}
	return result.Status, nil
}

func (m *machine) Upload(ctx context.Context, from, to string) error {
	return m.s.peer.Call(ctx, pluginproto.MethodUpload, //nolint:wrapcheck // vgo says what failed
		pluginproto.UploadParams{Handle: m.wire.Handle, From: from, To: to}, nil)
}

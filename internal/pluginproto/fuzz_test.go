package pluginproto

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"reflect"
	"testing"
	"time"
)

// What a plugin sends is read by a Peer. Any bytes must end the connection
// cleanly when they run out, without a panic or a handler left running.
func FuzzPeer(f *testing.F) {
	f.Add([]byte(`{"jsonrpc":"2.0","id":1,"method":"host.output","params":{"text":"hi"}}` + "\n"))
	f.Add([]byte(`{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":1}}` + "\n"))
	f.Add([]byte(`{"jsonrpc":"2.0","id":"x","result":null}` + "\n" + `{"jsonrpc":"2.0","id":2,"error":{"code":1,"message":"m"}}`))
	f.Add([]byte(`[{"jsonrpc":"2.0","id":1,"method":"a"}]` + "\nnot json\n"))
	f.Add([]byte("{\"jsonrpc\":\"2.0\",\"id\":{},\"method\":\"\"}\n\n\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		handler := func(_ context.Context, method string, params json.RawMessage) (any, error) {
			if method == "panic" {
				panic("asked to")
			}
			return params, nil
		}
		p := NewPeer(context.Background(), bytes.NewReader(data), io.Discard, handler)
		select {
		case <-p.Done():
		case <-time.After(10 * time.Second):
			t.Fatal("the connection did not end with its input")
		}
		finished := make(chan struct{})
		go func() { p.Wait(); close(finished) }()
		select {
		case <-finished:
		case <-time.After(10 * time.Second):
			t.Fatal("a handler is still running")
		}
		if p.Err() == nil {
			t.Fatal("a closed connection has no error")
		}
	})
}

// Settings keeps every value as JSON carries it, and floats stay floats.
func FuzzSettings(f *testing.F) {
	f.Add([]byte(`{"a":1,"b":2.5,"c":[1e300,-0.0,{"d":3}],"e":"x","f":null,"g":true}`))
	f.Add([]byte(`{"n":4.9e-324,"m":1.7976931348623157e308}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var in map[string]any
		if json.Unmarshal(data, &in) != nil {
			return
		}
		out, err := json.Marshal(Settings(in))
		if err != nil {
			t.Fatalf("marshal %s: %v", data, err)
		}
		var back map[string]any
		if err := json.Unmarshal(out, &back); err != nil {
			t.Fatalf("read back %s: %v", out, err)
		}
		if !reflect.DeepEqual(in, back) {
			t.Fatalf("%s came back as %s", data, out)
		}
	})
}

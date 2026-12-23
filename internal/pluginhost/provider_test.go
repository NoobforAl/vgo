package pluginhost

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// probeProvider answers with what it was given.
type probeProvider struct{ sdk.Provider }

func (probeProvider) Usable(context.Context) error { return errors.New("not on this computer") }

func (probeProvider) State(_ context.Context, m sdk.ProviderMachine) (sdk.MachineState, error) {
	if m.Settings()["exit"] == true {
		os.Exit(4)
	}
	return sdk.MachineState(m.ID()), nil
}

func (probeProvider) Create(ctx context.Context, m sdk.ProviderMachine) error {
	if m.Box() == nil || m.Box().Format != "x" || m.DataDir() != "data" || m.ProjectDir() != "project" ||
		m.Settings()["ratio"] != 1.5 || m.Settings()["count"] != int64(2) || len(m.Ports()) != 1 || m.Ports()[0].Guest != 80 {
		return errors.New("the machine did not arrive")
	}
	m.Output("making " + m.Name())
	return m.Created(ctx, "id-1")
}

func (probeProvider) SSHInfo(_ context.Context, m sdk.ProviderMachine) (*sdk.SSHInfo, error) {
	if m.ID() == "" {
		return nil, nil
	}
	return &sdk.SSHInfo{Host: "h", Port: 7, Username: "u", PrivateKeyPaths: []string{"k"}}, nil
}

func (probeProvider) Suspend(context.Context, sdk.ProviderMachine) error { return nil }
func (probeProvider) Resume(context.Context, sdk.ProviderMachine) error  { return nil }

// provided is an sdk.ProviderMachine that records.
type provided struct {
	id       string
	settings sdk.Values
	said     []string
}

func (p *provided) Name() string         { return "web" }
func (p *provided) ID() string           { return p.id }
func (p *provided) ProjectDir() string   { return "project" }
func (p *provided) DataDir() string      { return "data" }
func (p *provided) Settings() sdk.Values { return p.settings }
func (p *provided) Box() *sdk.Box        { return &sdk.Box{Name: "b", Format: "x"} }
func (p *provided) Ports() []sdk.ForwardedPort {
	return []sdk.ForwardedPort{{Guest: 80, Host: 8080}}
}
func (p *provided) Output(msg string) { p.said = append(p.said, msg) }
func (p *provided) Created(_ context.Context, id string) error {
	p.id = id
	return nil
}

func TestProvider(t *testing.T) {
	c := start(t, nil)
	d := c.Description()
	want := []pluginproto.Provider{{Type: "probevm", BoxFormats: []string{"x"}, Suspend: true}}
	if d.Protocol != pluginproto.Version || !reflect.DeepEqual(d.Providers, want) {
		t.Errorf("protocol %d, providers %+v", d.Protocol, d.Providers)
	}
	p := c.Provider("probevm")
	if err := p.Usable(t.Context()); err == nil || err.Error() != "not on this computer" {
		t.Errorf("Usable: %v", err)
	}
	m := &provided{settings: sdk.Values{"ratio": 1.5, "count": int64(2)}}
	if info, err := p.SSHInfo(t.Context(), m); info != nil || err != nil {
		t.Errorf("SSHInfo: %+v, %v", info, err)
	}
	if err := p.Create(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if m.id != "id-1" || !reflect.DeepEqual(m.said, []string{"making web"}) {
		t.Errorf("ID %q, said %q", m.id, m.said)
	}
	if info, err := p.SSHInfo(t.Context(), m); err != nil || info.Host != "h" || info.Port != 7 || info.PrivateKeyPaths[0] != "k" {
		t.Errorf("SSHInfo: %+v, %v", info, err)
	}
	if err := p.Suspend(t.Context(), m); err != nil {
		t.Error(err)
	}
	if _, err := p.Snapshots(t.Context(), m); err == nil || !strings.Contains(err.Error(), "no snapshots") {
		t.Errorf("Snapshots: %v", err)
	}
	if len(c.machines) != 0 {
		t.Errorf("%d machines are still registered", len(c.machines))
	}
	m.settings = sdk.Values{"exit": true}
	if _, err := p.State(t.Context(), m); !errors.Is(err, pluginproto.ErrClosed) {
		t.Errorf("a crash: %v", err)
	}
	<-p.Done()
}

// A plugin that was built before there were providers still works.
func TestOldestProtocol(t *testing.T) {
	c, err := dial(t, pluginproto.Description{Protocol: pluginproto.Oldest, Name: "old"})
	if err != nil || c.Description().Name != "old" {
		t.Fatalf("%v", err)
	}
	if _, err := dial(t, pluginproto.Description{Protocol: pluginproto.Oldest - 1, Name: "older"}); !errors.Is(err, ErrProtocol) {
		t.Errorf("got %v", err)
	}
}

// dial connects to a plugin that says this about itself.
func dial(t *testing.T, d pluginproto.Description) (*Client, error) {
	t.Helper()
	fromPlugin, toHost := io.Pipe()
	fromHost, toPlugin := io.Pipe()
	other := describer(t, fromHost, toHost, d)
	return connect(t.Context(), "a-plugin", fromPlugin, toPlugin, func() error {
		err := errors.Join(toPlugin.Close(), toHost.Close())
		<-other.Done()
		return err
	})
}

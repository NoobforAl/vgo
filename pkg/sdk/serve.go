package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/NoobforAl/vgo/internal/pluginproto"
)

// shutdownWait is how long calls that are still running get to end once vgo has
// closed the connection.
const shutdownWait = 3 * time.Second

// Serve answers vgo until vgo closes the connection, and is the whole main of a
// plugin. It takes over standard input and output: what the plugin prints goes
// to standard error, which vgo shows to the user.
func Serve(p Plugin) {
	if os.Getenv(pluginproto.CookieEnv) != pluginproto.Cookie {
		fmt.Fprintf(os.Stderr, "%s is a vgo plugin and does nothing on its own.\n"+
			"Add it with: vgo plugin install <its directory or program>\n", p.Name)
		os.Exit(1)
	}
	in, out := os.Stdin, os.Stdout
	os.Stdout = os.Stderr
	if null, err := os.Open(os.DevNull); err == nil {
		os.Stdin = null
	}
	// Ctrl-C reaches the plugin too. vgo decides what it means and says so.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)

	if err := serve(p, in, out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// server is a plugin answering one connection.
type server struct {
	plugin      Plugin
	description pluginproto.Description
	// ready is closed once peer is set.
	ready chan struct{}
	peer  *pluginproto.Peer

	mu           sync.Mutex
	next         uint64
	provisioners map[uint64]Provisioner
	folders      map[string]SyncedFolder
	streams      map[uint64]GuestCommand
}

func serve(p Plugin, r io.Reader, w io.Writer) error {
	description, err := describe(p)
	if err != nil {
		return err
	}
	s := &server{
		plugin:       p,
		description:  description,
		ready:        make(chan struct{}),
		provisioners: make(map[uint64]Provisioner),
		folders:      make(map[string]SyncedFolder),
		streams:      make(map[uint64]GuestCommand),
	}
	s.peer = pluginproto.NewPeer(context.Background(), r, w, s.handle)
	close(s.ready)
	<-s.peer.Done()

	finished := make(chan struct{})
	go func() {
		defer close(finished)
		s.peer.Wait()
	}()
	select {
	case <-finished:
	case <-time.After(shutdownWait):
	}
	if err := s.peer.Err(); err != nil && err != pluginproto.ErrClosed { //nolint:errorlint // the bare value is the clean end
		return fmt.Errorf("talk to vgo: %w", err)
	}
	return nil
}

// describe checks the plugin and says what it provides.
func describe(p Plugin) (pluginproto.Description, error) {
	d := pluginproto.Description{Protocol: pluginproto.Oldest, Name: p.Name, Version: p.Version}
	if !pluginproto.ValidName(p.Name) {
		return d, fmt.Errorf("the plugin name %q is not allowed", p.Name)
	}
	seen := map[string]bool{}
	add := func(kind, name string) error {
		if !pluginproto.ValidName(name) {
			return fmt.Errorf("the %s name %q is not allowed", kind, name)
		}
		if seen[kind+" "+name] {
			return fmt.Errorf("the %s %q is there twice", kind, name)
		}
		seen[kind+" "+name] = true
		return nil
	}
	for _, c := range p.Commands {
		if c == nil {
			return d, errors.New("a command is nil")
		}
		info := c.Info()
		if err := add("command", info.Name); err != nil {
			return d, err
		}
		wire := pluginproto.Command{Name: info.Name, Synopsis: info.Synopsis}
		for _, f := range info.Flags {
			wire.Flags = append(wire.Flags, pluginproto.Flag(f))
		}
		d.Commands = append(d.Commands, wire)
	}
	for _, f := range p.Provisioners {
		if err := add("provisioner", f.Type); err != nil {
			return d, err
		}
		if f.New == nil {
			return d, fmt.Errorf("the provisioner %q has no New function", f.Type)
		}
		d.Provisioners = append(d.Provisioners, f.Type)
	}
	for _, f := range p.SyncedFolders {
		if err := add("synced folder", f.Type); err != nil {
			return d, err
		}
		if f.New == nil {
			return d, fmt.Errorf("the synced folder %q has no New function", f.Type)
		}
		d.SyncedFolders = append(d.SyncedFolders, f.Type)
	}
	for _, f := range p.Providers {
		if err := add("provider", f.Type); err != nil {
			return d, err
		}
		wire, err := describeProvider(f)
		if err != nil {
			return d, err
		}
		d.Providers = append(d.Providers, wire)
	}
	if len(d.Providers) > 0 {
		d.Protocol = pluginproto.Version
	}
	return d, nil
}

// params reads the parameters of a call. Whole numbers stay whole in settings.
func params[T any](data json.RawMessage) (T, error) {
	var v T
	d := json.NewDecoder(bytesReader(data))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return v, fmt.Errorf("read the call: %w", err)
	}
	return v, nil
}

func (s *server) handle(ctx context.Context, method string, data json.RawMessage) (any, error) {
	<-s.ready
	switch method {
	case pluginproto.MethodDescribe:
		return s.description, nil
	case pluginproto.MethodRun:
		return s.run(ctx, data)
	case pluginproto.MethodConfigure:
		return s.configure(ctx, data)
	case pluginproto.MethodProvision:
		return s.provision(ctx, data)
	case pluginproto.MethodUsable, pluginproto.MethodEnable:
		return s.folder(ctx, method, data)
	case pluginproto.MethodStream:
		return s.stream(data)
	}
	if strings.HasPrefix(method, "provider.") {
		return s.provider(ctx, method, data)
	}
	return nil, fmt.Errorf("the plugin does not know the call %q", method)
}

func (s *server) run(ctx context.Context, data json.RawMessage) (any, error) {
	p, err := params[pluginproto.RunParams](data)
	if err != nil {
		return nil, err
	}
	for _, c := range s.plugin.Commands {
		if c.Info().Name != p.Command {
			continue
		}
		status, err := c.Run(ctx, &env{s: s, ctx: ctx, dir: p.ProjectDir}, p.Args)
		if err != nil {
			return nil, err //nolint:wrapcheck // the plugin's own words
		}
		return pluginproto.StatusResult{Status: status}, nil
	}
	return nil, fmt.Errorf("the plugin has no command %q", p.Command)
}

func (s *server) configure(ctx context.Context, data json.RawMessage) (any, error) {
	p, err := params[pluginproto.ConfigureParams](data)
	if err != nil {
		return nil, err
	}
	for _, f := range s.plugin.Provisioners {
		if f.Type != p.Type {
			continue
		}
		made := f.New()
		if made == nil {
			return nil, fmt.Errorf("the New function of the provisioner %q returned nil", p.Type)
		}
		settings := Values{}
		for k, v := range p.Settings {
			settings[k] = plain(v)
		}
		if err := made.Configure(ctx, settings); err != nil {
			return nil, err //nolint:wrapcheck // the plugin's own words
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.next++
		s.provisioners[s.next] = made
		return pluginproto.InstanceResult{Instance: s.next}, nil
	}
	return nil, fmt.Errorf("the plugin has no provisioner %q", p.Type)
}

func (s *server) provision(ctx context.Context, data json.RawMessage) (any, error) {
	p, err := params[pluginproto.ProvisionParams](data)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	made := s.provisioners[p.Instance]
	s.mu.Unlock()
	if made == nil {
		return nil, fmt.Errorf("there is no provisioner %d", p.Instance)
	}
	return nil, made.Provision(ctx, s.machine(ctx, p.Machine)) //nolint:wrapcheck // the plugin's own words
}

func (s *server) folder(ctx context.Context, method string, data json.RawMessage) (any, error) {
	p, err := params[pluginproto.FolderParams](data)
	if err != nil {
		return nil, err
	}
	made, err := s.syncedFolder(p.Type)
	if err != nil {
		return nil, err
	}
	m := s.machine(ctx, p.Machine)
	if method == pluginproto.MethodUsable {
		return nil, made.Usable(ctx, m) //nolint:wrapcheck // the plugin's own words
	}
	folders := make([]Folder, 0, len(p.Folders))
	for _, f := range p.Folders {
		options := Values{}
		for k, v := range f.Options {
			options[k] = plain(v)
		}
		folders = append(folders, Folder{ID: f.ID, HostPath: f.HostPath, GuestPath: f.GuestPath, Options: options})
	}
	return nil, made.Enable(ctx, m, folders) //nolint:wrapcheck // the plugin's own words
}

// syncedFolder returns the one synced folder of a type that this process uses.
func (s *server) syncedFolder(kind string) (SyncedFolder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if made, ok := s.folders[kind]; ok {
		return made, nil
	}
	for _, f := range s.plugin.SyncedFolders {
		if f.Type != kind {
			continue
		}
		made := f.New()
		if made == nil {
			return nil, fmt.Errorf("the New function of the synced folder %q returned nil", kind)
		}
		s.folders[kind] = made
		return made, nil
	}
	return nil, fmt.Errorf("the plugin has no synced folder %q", kind)
}

// stream passes output of a guest command to the writer the plugin gave.
func (s *server) stream(data json.RawMessage) (any, error) {
	p, err := params[pluginproto.StreamParams](data)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	c, ok := s.streams[p.Stream]
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("there is no stream %d", p.Stream)
	}
	w := c.Stdout
	if p.Stderr {
		w = c.Stderr
	}
	if w == nil {
		return nil, nil
	}
	if _, err := w.Write(p.Data); err != nil {
		return nil, fmt.Errorf("write the output of the command: %w", err)
	}
	return nil, nil
}

package docker

// A Docker engine small enough to read, served over HTTP so that the real
// client of Docker talks to it.

import (
	"archive/tar"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
)

type fakeContainer struct {
	id, name string
	config   container.Config
	host     container.HostConfig
	running  bool
	paused   bool
	exitCode int
	networks map[string]*network.EndpointSettings // by network ID
	started  chan struct{}                        // closed at the first start
	exited   chan struct{}
	stops    []int // the timeouts it was stopped with
}

type fakeImage struct {
	id     string
	refs   []string
	labels map[string]string
}

type fakeNetwork struct {
	ID, Name string
	Labels   map[string]string
	IPAM     network.IPAM
}

type engine struct {
	t      *testing.T
	server *httptest.Server

	mu         sync.Mutex
	id         string
	containers []*fakeContainer
	images     []*fakeImage
	networks   []*fakeNetwork
	requests   []string // "METHOD /path"
	next       int

	exitAtStart bool   // containers end as soon as they start
	startError  string // starting fails
	pullError   string
	buildError  string
	logs        string
	execCommand []string
	execUser    string
	execExit    int
	runExit     int
	context     map[string]string // the files of the last build
	buildQuery  map[string]string
}

var versioned = regexp.MustCompile(`^/v[0-9.]+`)

func newEngine(t *testing.T) *engine {
	e := &engine{t: t, id: "engine-1", logs: "hello from the container\n"}
	e.networks = []*fakeNetwork{{
		ID: "bridge-id", Name: "bridge",
		IPAM: network.IPAM{Config: []network.IPAMConfig{{Subnet: netip.MustParsePrefix("172.17.0.0/16")}}},
	}}
	e.server = httptest.NewServer(http.HandlerFunc(e.serve))
	t.Cleanup(e.server.Close)
	return e
}

func (e *engine) newID(kind string) string {
	e.next++
	return fmt.Sprintf("%s%04d%s", kind, e.next, strings.Repeat("0", 12))
}

func (e *engine) container(ref string) *fakeContainer {
	for _, c := range e.containers {
		if c.id == ref || c.name == ref {
			return c
		}
	}
	return nil
}

func (e *engine) image(ref string) *fakeImage {
	for _, i := range e.images {
		if i.id == ref || slices.Contains(i.refs, ref) {
			return i
		}
	}
	return nil
}

func (e *engine) network(ref string) *fakeNetwork {
	for _, n := range e.networks {
		if n.ID == ref || n.Name == ref {
			return n
		}
	}
	return nil
}

// all returns the containers, for a test to look at.
func (e *engine) all() []*fakeContainer {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.containers)
}

func (e *engine) only() *fakeContainer {
	e.t.Helper()
	all := e.all()
	if len(all) != 1 {
		e.t.Fatalf("the engine has %d containers, want 1", len(all))
	}
	return all[0]
}

func (e *engine) imageIDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, i := range e.images {
		out = append(out, i.id)
	}
	return out
}

func (e *engine) networkNames() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, n := range e.networks {
		out = append(out, n.Name)
	}
	slices.Sort(out)
	return out
}

// count returns how many requests start with the text.
func (e *engine) count(prefix string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, r := range e.requests {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}

func fail(w http.ResponseWriter, status int, message string) {
	reply(w, status, map[string]string{"message": message})
}

func (e *engine) serve(w http.ResponseWriter, r *http.Request) {
	path := versioned.ReplaceAllString(r.URL.Path, "")
	if path == "/_ping" {
		w.Header().Set("Api-Version", "1.51")
		w.WriteHeader(http.StatusOK)
		return
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	e.mu.Lock()
	e.requests = append(e.requests, r.Method+" "+path)
	switch {
	case path == "/info":
		defer e.mu.Unlock()
		reply(w, 200, map[string]any{"ID": e.id})
	case parts[0] == "containers":
		e.containerRequest(w, r, parts[1:]) // unlocks
	case parts[0] == "exec":
		e.execRequest(w, r, parts[1:]) // unlocks
	case parts[0] == "images" || path == "/build":
		defer e.mu.Unlock()
		e.imageRequest(w, r, path)
	case parts[0] == "networks":
		defer e.mu.Unlock()
		e.networkRequest(w, r, parts[1:])
	default:
		e.mu.Unlock()
		e.t.Errorf("unexpected request %s %s", r.Method, path)
		fail(w, 500, "unexpected request")
	}
}

func (e *engine) inspect(c *fakeContainer) container.InspectResponse {
	status := container.ContainerState("exited")
	switch {
	case c.paused:
		status = "paused"
	case c.running:
		status = "running"
	}
	cfg, host := c.config, c.host
	out := container.InspectResponse{
		ID: c.id, Name: "/" + c.name, Config: &cfg, HostConfig: &host,
		State:           &container.State{Status: status, Running: c.running, Paused: c.paused, ExitCode: c.exitCode},
		NetworkSettings: &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{}},
	}
	if c.running {
		out.NetworkSettings.Ports = e.published(c)
	}
	out.NetworkSettings.Networks["bridge"] = &network.EndpointSettings{
		NetworkID: "bridge-id", IPAddress: netip.MustParseAddr("172.17.0.2"),
	}
	for id, settings := range c.networks {
		if n := e.network(id); n != nil {
			s := *settings
			s.NetworkID = n.ID
			out.NetworkSettings.Networks[n.Name] = &s
		}
	}
	return out
}

func (e *engine) published(c *fakeContainer) network.PortMap {
	out := network.PortMap{}
	random := 49152
	for port, bindings := range c.host.PortBindings {
		for _, b := range bindings {
			if !b.HostIP.IsValid() {
				b.HostIP = netip.IPv4Unspecified()
			}
			if b.HostPort == "" {
				b.HostPort = strconv.Itoa(random)
				random++
			}
			out[port] = append(out[port], b)
		}
	}
	return out
}

func (e *engine) containerRequest(w http.ResponseWriter, r *http.Request, parts []string) {
	switch {
	case len(parts) == 1 && parts[0] == "create":
		defer e.mu.Unlock()
		var body container.CreateRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			fail(w, 400, err.Error())
			return
		}
		name := r.URL.Query().Get("name")
		if e.container(name) != nil {
			fail(w, 409, "the name is in use")
			return
		}
		if e.image(body.Image) == nil {
			fail(w, 404, "No such image: "+body.Image)
			return
		}
		c := e.add(name, *body.Config, *body.HostConfig)
		reply(w, 201, map[string]any{"Id": c.id})
		return
	case len(parts) == 1 && parts[0] == "json":
		defer e.mu.Unlock()
		var filters map[string]map[string]bool
		_ = json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filters)
		out := []container.Summary{}
		for _, c := range e.containers {
			if !c.running && r.URL.Query().Get("all") == "" {
				continue
			}
			if want := filters["network"]; len(want) > 0 {
				joined := false
				for id := range c.networks {
					joined = joined || want[id]
				}
				if !joined {
					continue
				}
			}
			s := container.Summary{ID: c.id, Labels: c.config.Labels}
			if c.running {
				for port, bindings := range e.published(c) {
					for _, b := range bindings {
						public, _ := strconv.ParseUint(b.HostPort, 10, 16)
						s.Ports = append(s.Ports, container.PortSummary{
							IP: b.HostIP, PrivatePort: port.Num(), PublicPort: uint16(public), Type: string(port.Proto()),
						})
					}
				}
			}
			out = append(out, s)
		}
		reply(w, 200, out)
		return
	}
	c := e.container(parts[0])
	if c == nil {
		e.mu.Unlock()
		fail(w, 404, "No such container: "+parts[0])
		return
	}
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}
	switch action {
	case "attach":
		e.mu.Unlock()
		e.attach(w, r, c)
		return
	case "wait":
		e.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-c.exited:
			_ = json.NewEncoder(w).Encode(map[string]any{"StatusCode": e.runExit})
		case <-r.Context().Done():
		}
		return
	}
	defer e.mu.Unlock()
	switch {
	case r.Method == http.MethodDelete:
		if c.running && r.URL.Query().Get("force") == "" {
			fail(w, 409, "the container is running")
			return
		}
		e.containers = slices.DeleteFunc(e.containers, func(x *fakeContainer) bool { return x == c })
		reply(w, 204, nil)
	case action == "json":
		reply(w, 200, e.inspect(c))
	case action == "start":
		e.start(w, c)
	case action == "stop":
		timeout, _ := strconv.Atoi(r.URL.Query().Get("t"))
		c.stops = append(c.stops, timeout)
		c.running, c.paused = false, false
		reply(w, 204, nil)
	case action == "unpause":
		c.paused = false
		reply(w, 204, nil)
	case action == "logs":
		w.WriteHeader(200)
		if c.config.Tty {
			_, _ = io.WriteString(w, e.logs)
		} else {
			_, _ = w.Write(frame(1, e.logs))
		}
	case action == "exec":
		var body struct {
			Cmd  []string
			User string
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		e.execCommand, e.execUser = body.Cmd, body.User
		reply(w, 201, map[string]string{"Id": "exec-" + c.id})
	default:
		e.t.Errorf("unexpected request on a container: %s %s", r.Method, action)
		fail(w, 500, "unexpected request")
	}
}

func (e *engine) containerConfig() container.Config {
	return container.Config{Labels: map[string]string{}}
}

func (e *engine) hostWithPort(guest uint16, host string) container.HostConfig {
	port, _ := network.PortFrom(guest, network.TCP)
	return container.HostConfig{PortBindings: network.PortMap{port: {{HostPort: host}}}}
}

// add stores a new container. The caller holds the lock.
func (e *engine) add(name string, cfg container.Config, host container.HostConfig) *fakeContainer {
	c := &fakeContainer{
		id: e.newID("c"), name: name, config: cfg, host: host,
		networks: map[string]*network.EndpointSettings{},
		started:  make(chan struct{}), exited: make(chan struct{}),
	}
	e.containers = append(e.containers, c)
	return c
}

func (e *engine) start(w http.ResponseWriter, c *fakeContainer) {
	if e.startError != "" {
		fail(w, 500, e.startError)
		return
	}
	c.running = true
	select {
	case <-c.started:
	default:
		close(c.started)
	}
	if e.exitAtStart {
		c.running, c.exitCode = false, 3
	}
	reply(w, 204, nil)
}

func frame(stream byte, text string) []byte {
	out := make([]byte, 8, 8+len(text))
	out[0] = stream
	binary.BigEndian.PutUint32(out[4:], uint32(len(text)))
	return append(out, text...)
}

const upgraded = "HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\n" +
	"Connection: Upgrade\r\nUpgrade: tcp\r\n\r\n"

// attach streams what a container of "docker-run" writes, then ends it.
func (e *engine) attach(w http.ResponseWriter, r *http.Request, c *fakeContainer) {
	conn, buffered, err := w.(http.Hijacker).Hijack()
	if err != nil {
		e.t.Error(err)
		return
	}
	defer func() { _ = conn.Close() }()
	if _, err := io.WriteString(conn, upgraded); err != nil {
		return
	}
	<-c.started
	var input []byte
	if r.URL.Query().Get("stdin") != "" {
		input, _ = io.ReadAll(buffered)
	}
	text := "ran: " + strings.Join(c.config.Cmd, " ") + "\n" + string(input)
	if c.config.Tty {
		_, _ = io.WriteString(conn, text)
	} else {
		_, _ = conn.Write(frame(1, text))
		_, _ = conn.Write(frame(2, "to stderr\n"))
	}
	e.mu.Lock()
	c.running, c.exitCode = false, e.runExit
	if c.host.AutoRemove {
		e.containers = slices.DeleteFunc(e.containers, func(x *fakeContainer) bool { return x == c })
	}
	e.mu.Unlock()
	close(c.exited)
}

func (e *engine) execRequest(w http.ResponseWriter, r *http.Request, parts []string) {
	switch parts[1] {
	case "json":
		defer e.mu.Unlock()
		reply(w, 200, map[string]any{"ID": parts[0], "Running": false, "ExitCode": e.execExit})
	case "start":
		var body struct{ Detach, Tty bool }
		_ = json.NewDecoder(r.Body).Decode(&body)
		command := strings.Join(e.execCommand, " ")
		e.mu.Unlock()
		if body.Detach {
			reply(w, 200, nil)
			return
		}
		conn, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			e.t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		if _, err := io.WriteString(conn, upgraded); err != nil {
			return
		}
		var input []byte
		// "cat" reads its input to the end.
		if command == "cat" {
			input, _ = io.ReadAll(buffered)
		}
		text := "exec: " + command + "\n" + string(input)
		if body.Tty {
			_, _ = io.WriteString(conn, text)
			return
		}
		_, _ = conn.Write(frame(1, text))
		_, _ = conn.Write(frame(2, "to stderr\n"))
	default:
		e.mu.Unlock()
		fail(w, 500, "unexpected request")
	}
}

func (e *engine) imageRequest(w http.ResponseWriter, r *http.Request, path string) {
	switch {
	case path == "/build":
		e.build(w, r)
	case path == "/images/create":
		ref := strings.TrimPrefix(r.URL.Query().Get("fromImage"), "docker.io/library/")
		if tag := r.URL.Query().Get("tag"); tag != "latest" {
			ref += ":" + tag
		}
		w.WriteHeader(200)
		if e.pullError != "" {
			_ = json.NewEncoder(w).Encode(map[string]any{"errorDetail": map[string]any{"message": e.pullError}})
			return
		}
		if e.image(ref) == nil {
			e.images = append(e.images, &fakeImage{id: "sha256:" + e.newID("p"), refs: []string{ref}})
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "Downloaded " + ref})
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/json"):
		ref := strings.TrimSuffix(strings.TrimPrefix(path, "/images/"), "/json")
		i := e.image(ref)
		if i == nil {
			fail(w, 404, "No such image: "+ref)
			return
		}
		reply(w, 200, map[string]any{"Id": i.id, "Config": map[string]any{"Labels": i.labels}})
	case r.Method == http.MethodDelete:
		i := e.image(strings.TrimPrefix(path, "/images/"))
		if i == nil {
			fail(w, 404, "No such image")
			return
		}
		for _, c := range e.containers {
			if c.config.Image == i.id {
				fail(w, 409, "the image is in use")
				return
			}
		}
		e.images = slices.DeleteFunc(e.images, func(x *fakeImage) bool { return x == i })
		reply(w, 200, []any{})
	default:
		e.t.Errorf("unexpected request on images: %s %s", r.Method, path)
		fail(w, 500, "unexpected request")
	}
}

func (e *engine) build(w http.ResponseWriter, r *http.Request) {
	files := map[string]string{}
	archive := tar.NewReader(r.Body)
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		content, _ := io.ReadAll(archive)
		files[header.Name] = string(content)
	}
	e.context = files
	e.buildQuery = map[string]string{}
	for k := range r.URL.Query() {
		e.buildQuery[k] = r.URL.Query().Get(k)
	}
	w.WriteHeader(200)
	out := json.NewEncoder(w)
	_ = out.Encode(map[string]string{"stream": "Step 1/2 : FROM alpine\n"})
	if e.buildError != "" {
		_ = out.Encode(map[string]any{"errorDetail": map[string]any{"message": e.buildError}})
		return
	}
	var labels map[string]string
	_ = json.Unmarshal([]byte(e.buildQuery["labels"]), &labels)
	id := e.addImage(labels)
	_ = out.Encode(map[string]any{"aux": map[string]string{"ID": id}})
	_ = out.Encode(map[string]string{"stream": "Successfully built\n"})
}

// addImage stores a built image. The caller holds the lock.
func (e *engine) addImage(labels map[string]string) string {
	i := &fakeImage{id: "sha256:" + e.newID("b"), labels: maps.Clone(labels)}
	e.images = append(e.images, i)
	return i.id
}

func (e *engine) networkRequest(w http.ResponseWriter, r *http.Request, parts []string) {
	show := func(n *fakeNetwork) map[string]any {
		return map[string]any{"Id": n.ID, "Name": n.Name, "Labels": n.Labels, "IPAM": n.IPAM}
	}
	switch {
	case len(parts) == 0:
		out := []map[string]any{}
		for _, n := range e.networks {
			out = append(out, show(n))
		}
		reply(w, 200, out)
		return
	case parts[0] == "create":
		var body struct {
			Name   string
			Labels map[string]string
			IPAM   *network.IPAM
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if e.network(body.Name) != nil {
			fail(w, 409, "the network exists")
			return
		}
		n := &fakeNetwork{ID: e.newID("n"), Name: body.Name, Labels: body.Labels}
		if body.IPAM != nil {
			n.IPAM = *body.IPAM
		}
		e.networks = append(e.networks, n)
		reply(w, 201, map[string]string{"Id": n.ID})
		return
	}
	n := e.network(parts[0])
	if n == nil {
		fail(w, 404, "No such network")
		return
	}
	switch {
	case len(parts) == 2 && parts[1] == "connect":
		var body struct {
			Container      string
			EndpointConfig *network.EndpointSettings
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		c := e.container(body.Container)
		if c == nil {
			fail(w, 404, "No such container")
			return
		}
		c.networks[n.ID] = body.EndpointConfig
		reply(w, 200, nil)
	case r.Method == http.MethodGet:
		reply(w, 200, show(n))
	case r.Method == http.MethodDelete:
		e.networks = slices.DeleteFunc(e.networks, func(x *fakeNetwork) bool { return x == n })
		reply(w, 204, nil)
	default:
		fail(w, 500, "unexpected request")
	}
}

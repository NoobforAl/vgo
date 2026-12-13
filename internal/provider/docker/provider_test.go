package docker

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/network"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
)

const sleeper = `d.image = "alpine:3"` + "\n" + `d.cmd = ["sleep", "100"]`

func published(c *fakeContainer) []string {
	var out []string
	for port, bindings := range c.host.PortBindings {
		for _, b := range bindings {
			address := ""
			if b.HostIP.IsValid() {
				address = b.HostIP.String()
			}
			out = append(out, address+":"+b.HostPort+":"+port.String())
		}
	}
	slices.Sort(out)
	return out
}

func TestUpCreatesWhatIsConfigured(t *testing.T) {
	h := newHarness(t, vagrantfile(
		`config.vm.hostname = "web"`,
		`config.vm.network "forwarded_port", guest: 80, host: 8080`,
		`config.vm.network "forwarded_port", guest: 53, host: 5353, protocol: "udp", host_ip: "127.0.0.1"`,
		`config.vm.synced_folder "extra", "/extra", create: true, mount_options: ["ro"]`,
		provided(sleeper,
			`d.env = { "B" => "two", "A" => 1 }`,
			`d.ports = ["9000:90"]`,
			`d.expose = [70]`,
			`d.volumes = ["cache:/cache", "./data:/data:ro", "/scratch"]`,
			`d.privileged = true`),
	))
	m := h.must("up")

	c := h.engine.only()
	if c.config.Image != "alpine:3" || !slices.Equal(c.config.Cmd, []string{"sleep", "100"}) || c.config.Hostname != "web" {
		t.Errorf("config = %+v", c.config)
	}
	if !slices.Equal(c.config.Env, []string{"A=1", "B=two"}) || !c.host.Privileged {
		t.Errorf("env %q, privileged %v", c.config.Env, c.host.Privileged)
	}
	// The SSH port is left out without has_ssh.
	want := []string{"127.0.0.1:5353:53/udp", ":8080:80/tcp", ":9000:90/tcp"}
	if got := published(c); !slices.Equal(got, want) {
		t.Errorf("ports = %q", got)
	}
	var exposed []string
	for p := range c.config.ExposedPorts {
		exposed = append(exposed, p.String())
	}
	slices.Sort(exposed)
	if !slices.Equal(exposed, []string{"53/udp", "70/tcp", "80/tcp", "90/tcp"}) {
		t.Errorf("exposed = %q", exposed)
	}
	project := m.ProjectDir()
	// A synced folder is followed to where it really is, as for the other
	// providers, and docker.volumes are passed as written. The temporary
	// directory can be behind a link or have a short name.
	followed, err := filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	binds := []string{
		filepath.Join(followed, "extra") + ":/extra:ro",
		followed + ":/vagrant",
		"cache:/cache",
		filepath.Join(project, "data") + ":/data:ro",
	}
	if !slices.Equal(c.host.Binds, binds) {
		t.Errorf("binds = %q, want %q", c.host.Binds, binds)
	}
	if _, ok := c.config.Volumes["/scratch"]; !ok {
		t.Errorf("anonymous volumes = %v", c.config.Volumes)
	}
	if info, err := os.Stat(filepath.Join(project, "extra")); err != nil || !info.IsDir() {
		t.Errorf("the folder with create was not made: %v", err)
	}
	if !strings.HasPrefix(c.name, "myproject_default_") {
		t.Errorf("name = %q", c.name)
	}
	if c.config.Labels[labelOwner] == "" || c.config.Labels[labelMachine] != "default" || c.config.Labels[labelProject] != project {
		t.Errorf("labels = %v", c.config.Labels)
	}
	if m.ID() != c.id || !c.running || h.state() != "running" {
		t.Errorf("id %q of %q, state %q", m.ID(), c.id, h.state())
	}
	if h.engine.count("POST /images/create") != 1 {
		t.Error("the missing image was not pulled once")
	}
	if h.said("Waiting for machine") || len(h.guest.logins) != 0 {
		t.Error("vgo reached into a container without has_ssh")
	}
	ports, err := m.Provider().(core.PortLister).ForwardedPorts(t.Context())
	if err != nil || !slices.Contains(ports, core.ForwardedPort{Guest: 80, Host: 8080}) {
		t.Errorf("forwarded ports = %v, %v", ports, err)
	}

	h.must("up")
	if h.engine.count("POST /containers/create") != 1 || !h.said("already running") {
		t.Errorf("a second up: %s", h.ui.Text())
	}
}

func TestHaltUpReloadDestroy(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(sleeper, `d.stop_timeout = 7`)))
	h.must("halt")
	if !h.said("hasn't been created") {
		t.Errorf("halt of nothing: %s", h.ui.Text())
	}
	h.must("up")
	first := h.engine.only().id

	h.must("halt")
	if c := h.engine.only(); c.running || !slices.Equal(c.stops, []int{7}) || h.state() != "stopped" {
		t.Errorf("halt: running %v, stops %v", c.running, c.stops)
	}
	h.must("up")
	if c := h.engine.only(); c.id != first || !c.running {
		t.Errorf("up started %q, want the stopped %q", c.id, first)
	}
	h.must("halt", func(r *action.Run) { core.ForceHaltKey.Set(r, true) })
	if got := h.engine.only().stops; got[len(got)-1] != 0 {
		t.Errorf("halt --force: stops %v", got)
	}
	h.engine.only().paused, h.engine.only().running = true, true
	if h.state() != "paused" {
		t.Errorf("state = %q", h.state())
	}
	h.must("up")
	if h.engine.count("POST /containers/"+first+"/unpause") != 1 {
		t.Error("up did not unpause")
	}

	h.file("Vagrantfile", vagrantfile(provided(`d.image = "alpine:3"`, `d.cmd = ["sleep", "200"]`)))
	h.must("reload")
	if c := h.engine.only(); c.id != first || !c.running || c.config.Cmd[1] != "100" {
		t.Errorf("reload made %+v", c)
	}
	if !h.said("settings of the container have changed") {
		t.Errorf("reload did not warn: %s", h.ui.Text())
	}

	m := h.must("destroy", func(r *action.Run) { core.ForceHaltKey.Set(r, true) })
	if len(h.engine.all()) != 0 || m.ID() != "" || h.state() != "not_created" {
		t.Errorf("destroy left %d containers, id %q", len(h.engine.all()), m.ID())
	}
	if _, err := os.Stat(m.Data().Dir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the data directory stays: %v", err)
	}
	// The image was pulled, not built: it is not vgo's to remove.
	if len(h.engine.imageIDs()) != 1 || h.engine.count("DELETE /images") != 0 {
		t.Errorf("destroy touched the pulled image: %v", h.engine.imageIDs())
	}
}

// The progress announces as many steps as it goes on to count.
func TestProgress(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		settings                   []string
		up, again, restart, reload []string
	}{
		{
			name:     "without SSH",
			settings: []string{provided(`d.image = "alpine"`)},
			up:       []string{"Bringing machine 'default' up 3/3"},
			restart:  []string{"Bringing machine 'default' up 1/1"},
			reload:   []string{"Reloading machine 'default' 1/1"},
		},
		{
			name:     "with SSH",
			settings: []string{provided(`d.image = "alpine"`, `d.has_ssh = true`)},
			up:       []string{"Bringing machine 'default' up 4/4"},
			restart:  []string{"Bringing machine 'default' up 2/2"},
			reload:   []string{"Reloading machine 'default' 2/2"},
		},
		{
			name: "with SSH and work to do",
			settings: []string{
				`config.vm.provision "shell", inline: "true"`,
				provided(`d.image = "alpine"`, `d.has_ssh = true`),
			},
			up:      []string{"Bringing machine 'default' up 4/4"},
			again:   []string{"Bringing machine 'default' up 1/1"},
			restart: []string{"Bringing machine 'default' up 2/2"},
			reload:  []string{"Reloading machine 'default' 2/2"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, vagrantfile(tc.settings...))
			check := func(name action.Name, want []string) {
				t.Helper()
				h.must(name)
				if got := h.progress.take(); !slices.Equal(got, want) {
					t.Errorf("%s: %q, want %q", name, got, want)
				}
			}
			check("up", tc.up)
			check("up", tc.again)
			h.must("halt")
			h.progress.take()
			check("up", tc.restart)
			check("reload", tc.reload)
		})
	}
}

func TestContainerOfSomebodyElseIsNotTouched(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(sleeper)))
	h.must("up")
	h.engine.only().config.Labels[labelOwner] = "another"
	for _, name := range []action.Name{"halt", "destroy", "reload", "up"} {
		if _, err := h.run(name); !errors.Is(err, ErrNotOurs) {
			t.Errorf("%s: %v, want ErrNotOurs", name, err)
		}
	}
	c := h.engine.only()
	if !c.running || len(c.stops) != 0 || h.engine.count("DELETE /containers") != 0 {
		t.Errorf("the container was touched: %+v", c)
	}
	if h.state() != "running" {
		t.Errorf("state = %q", h.state())
	}
}

func TestContainerRemovedByHandIsForgotten(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(sleeper)))
	h.must("up")
	h.engine.containers = nil
	if got := h.state(); got != "not_created" {
		t.Errorf("state = %q", got)
	}
	h.must("up")
	if !h.engine.only().running {
		t.Error("up did not make a new container")
	}
}

func TestOtherEngineKeepsTheMachine(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(sleeper)))
	id := h.must("up").ID()
	h.engine.containers, h.engine.id = nil, "engine-2"
	if _, err := h.machine().State(t.Context()); !errors.Is(err, ErrOtherEngine) {
		t.Errorf("state: %v, want ErrOtherEngine", err)
	}
	if _, err := h.run("destroy"); !errors.Is(err, ErrOtherEngine) {
		t.Errorf("destroy: %v, want ErrOtherEngine", err)
	}
	if h.machine().ID() != id {
		t.Error("the machine was forgotten")
	}
}

func TestContainerThatEndsAtOnce(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(sleeper)))
	h.engine.exitAtStart = true
	_, err := h.run("up")
	if !errors.Is(err, ErrStateStopped) || !strings.Contains(err.Error(), "hello from the container") {
		t.Errorf("up: %v", err)
	}
	// It is kept, so that its log can be read.
	if len(h.engine.all()) != 1 || h.machine().ID() == "" {
		t.Error("the container is gone")
	}

	h = newHarness(t, vagrantfile(provided(sleeper, `d.remains_running = false`)))
	h.engine.exitAtStart = true
	h.must("up")
	if h.state() != "stopped" {
		t.Errorf("state = %q", h.state())
	}
}

func TestFailedUpRemovesTheContainer(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(sleeper)))
	h.engine.startError = "port is already allocated"
	if _, err := h.run("up"); err == nil || !strings.Contains(err.Error(), "port is already allocated") {
		t.Fatalf("up: %v", err)
	}
	if len(h.engine.all()) != 0 || h.machine().ID() != "" {
		t.Errorf("a failed up left %d containers, id %q", len(h.engine.all()), h.machine().ID())
	}

	if _, err := h.run("up", func(r *action.Run) { core.KeepOnErrorKey.Set(r, true) }); err == nil {
		t.Fatal("up worked")
	}
	if len(h.engine.all()) != 1 || h.machine().ID() == "" {
		t.Error("--no-destroy-on-error did not keep the container")
	}
}

func TestPortCollision(t *testing.T) {
	h := newHarness(t, vagrantfile(`config.vm.network "forwarded_port", guest: 80, host: 8080`, provided(sleeper)))
	h.listening[8080] = true
	if _, err := h.run("up"); !errors.Is(err, ErrPortCollision) {
		t.Errorf("up: %v, want ErrPortCollision", err)
	}
	if len(h.engine.all()) != 0 {
		t.Error("a container was made")
	}

	h = newHarness(t, vagrantfile(
		`config.vm.network "forwarded_port", guest: 80, host: 8080, auto_correct: true`,
		provided(sleeper)))
	// The port is taken by another container, and the first free one by a program.
	other := h.engine.add("other", h.engine.containerConfig(), h.engine.hostWithPort(80, "8080"))
	other.running = true
	h.listening[2200] = true
	h.must("up")
	var made *fakeContainer
	for _, c := range h.engine.all() {
		if c != other {
			made = c
		}
	}
	if got := published(made); !slices.Equal(got, []string{":2201:80/tcp"}) {
		t.Errorf("ports = %q", got)
	}
	if !h.said("Fixed port collision") {
		t.Error("the user was not told")
	}
}

func TestBuild(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(`d.build_dir = "."`, `d.cmd = ["sleep", "100"]`)))
	h.file("Dockerfile", "FROM alpine\n")
	h.file(".dockerignore", "# comment\n**/*.log\nsecret\n!secret/keep\nDockerfile\n")
	h.file("app/main.sh", "echo")
	h.file("app/debug.log", "noise")
	h.file("secret/token", "x")
	h.file("secret/keep", "x")
	h.file(".vagrant/machines/other/docker/private_key", "key")

	m := h.must("up")
	got := slices.Sorted(maps.Keys(h.engine.context))
	want := []string{".dockerignore", "Dockerfile", "Vagrantfile", "app/", "app/main.sh", "secret/keep"}
	if !slices.Equal(got, want) {
		t.Errorf("build context = %q, want %q", got, want)
	}
	first := h.engine.only().config.Image
	if !strings.HasPrefix(first, "sha256:") || h.engine.buildQuery["dockerfile"] != "Dockerfile" {
		t.Errorf("image %q, query %v", first, h.engine.buildQuery)
	}
	if labels := h.engine.buildQuery["labels"]; !strings.Contains(labels, labelOwner) {
		t.Errorf("labels of the image = %s", labels)
	}

	h.must("up")
	if h.engine.count("POST /build") != 1 {
		t.Error("a second up built again")
	}

	// "reload" builds again and makes the container anew.
	old := h.engine.only().id
	h.must("reload")
	c := h.engine.only()
	if h.engine.count("POST /build") != 2 || c.id == old || c.config.Image == first || !c.running || m.ID() == c.id {
		t.Errorf("reload: container %q (was %q), image %q (was %q)", c.id, old, c.config.Image, first)
	}
	if got := h.engine.imageIDs(); !slices.Equal(got, []string{c.config.Image}) {
		t.Errorf("images = %v", got)
	}

	h.must("destroy")
	if got := h.engine.imageIDs(); len(got) != 0 {
		t.Errorf("destroy left the built image: %v", got)
	}
}

func TestBuildFailure(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(`d.build_dir = "."`)))
	h.file("Dockerfile", "FROM alpine\n")
	h.engine.buildError = "the --mount option requires BuildKit"
	_, err := h.run("up")
	if !errors.Is(err, ErrBuild) || !strings.Contains(err.Error(), "--mount") || !strings.Contains(err.Error(), "build_args") {
		t.Errorf("up: %v", err)
	}
	if len(h.engine.all()) != 0 || !h.said("Step 1/2") {
		t.Errorf("containers %d, said: %s", len(h.engine.all()), h.ui.Text())
	}
}

func TestPull(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(sleeper, `d.pull = true`)))
	h.engine.images = []*fakeImage{{id: "sha256:old", refs: []string{"alpine:3"}}}
	h.must("up")
	if h.engine.count("POST /images/create") != 1 {
		t.Error("pull = true did not pull an image that was there")
	}

	h = newHarness(t, vagrantfile(provided(sleeper)))
	h.engine.pullError = "pull access denied"
	_, err := h.run("up")
	if !errors.Is(err, ErrPull) || !strings.Contains(err.Error(), "pull access denied") || len(h.engine.all()) != 0 {
		t.Errorf("up: %v", err)
	}
}

func TestCreateArgsAndBuildArgsUseTheProgram(t *testing.T) {
	h := newHarness(t, vagrantfile(
		`config.vm.network "forwarded_port", guest: 80, host: 8080, host_ip: "127.0.0.1"`,
		provided(`d.build_dir = "ctx"`, `d.cmd = ["run", "a b"]`, `d.env = { "K" => "v" }`,
			`d.build_args = ["--build-arg", "X=1"]`, `d.create_args = ["--memory", "64m"]`,
			`d.name = "vgo-test-args"`),
		`config.vm.synced_folder ".", "/vagrant", disabled: true`,
	))
	h.file("ctx/Dockerfile", "FROM alpine\n")
	m := h.must("up")

	lines := h.program.lines()
	if len(lines) != 2 || h.engine.count("POST /build") != 0 || h.engine.count("POST /containers/create") != 0 {
		t.Fatalf("program calls %q", lines)
	}
	build := lines[0]
	context := filepath.Join(m.ProjectDir(), "ctx")
	for _, part := range []string{"build --iidfile ", "--label " + labelOwner + "=", "--build-arg X=1 " + context} {
		if !strings.Contains(build, part) {
			t.Errorf("build = %q, want %q in it", build, part)
		}
	}
	create := h.program.calls[1].Args
	image := h.engine.only().config.Image
	tail := []string{"--memory", "64m", image, "run", "a b"}
	if !slices.Equal(create[len(create)-len(tail):], tail) || create[0] != "create" {
		t.Errorf("create = %q", create)
	}
	joined := strings.Join(create, " ")
	for _, part := range []string{"--name vgo-test-args", "-e K=v", "-p 127.0.0.1:8080:80/tcp", "--label " + labelOwner + "="} {
		if !strings.Contains(joined, part) {
			t.Errorf("create = %q, want %q in it", joined, part)
		}
	}
	h.must("destroy")
	if len(h.engine.all()) != 0 || len(h.engine.imageIDs()) != 0 {
		t.Errorf("destroy left %d containers, images %v", len(h.engine.all()), h.engine.imageIDs())
	}

	h = newHarness(t, vagrantfile(provided(sleeper, `d.create_args = ["--bad"]`)))
	h.program.fails = "unknown flag: --bad"
	if _, err := h.run("up"); !errors.Is(err, ErrProgram) || !strings.Contains(err.Error(), "unknown flag") {
		t.Errorf("up: %v", err)
	}
	h.program.fails, h.program.missing = "", true
	if _, err := h.run("up"); !errors.Is(err, ErrProgramMissing) {
		t.Errorf("up: %v", err)
	}
}

func TestPrivateNetworks(t *testing.T) {
	h := newHarness(t, vagrantfile(
		`config.vm.network "private_network", ip: "172.28.5.10"`,
		`config.vm.network "private_network", type: "dhcp"`,
		provided(sleeper),
	))
	h.must("up")
	want := []string{"bridge", "vgo_network", "vgo_network_172.28.5.0_24"}
	if got := h.engine.networkNames(); !slices.Equal(got, want) {
		t.Fatalf("networks = %q", got)
	}
	c := h.engine.only()
	static := h.engine.network("vgo_network_172.28.5.0_24")
	if got := c.networks[static.ID]; got == nil || got.IPAMConfig == nil || got.IPAMConfig.IPv4Address.String() != "172.28.5.10" {
		t.Errorf("connected as %+v", got)
	}
	if static.IPAM.Config[0].Subnet.String() != "172.28.5.0/24" || static.Labels[labelNetwork] == "" {
		t.Errorf("network = %+v", static)
	}
	h.must("destroy")
	if got := h.engine.networkNames(); !slices.Equal(got, []string{"bridge"}) {
		t.Errorf("after destroy: %q", got)
	}
}

func TestNetworksOfOthersStay(t *testing.T) {
	h := newHarness(t, vagrantfile(`config.vm.network "private_network", ip: "10.9.0.5"`, provided(sleeper)))
	h.engine.networks = append(h.engine.networks, &fakeNetwork{
		ID: "theirs", Name: "theirs",
		IPAM: network.IPAM{Config: []network.IPAMConfig{{Subnet: netip.MustParsePrefix("10.9.0.0/16")}}},
	})
	h.must("up")
	if h.engine.count("POST /networks/create") != 0 || h.engine.only().networks["theirs"] == nil {
		t.Error("the network that holds the address was not used")
	}
	h.must("destroy")
	if h.engine.network("theirs") == nil || h.engine.count("DELETE /networks") != 0 {
		t.Error("destroy removed a network vgo did not make")
	}
}

func TestSharedNetworkStaysWhileUsed(t *testing.T) {
	h := newHarness(t, vagrantfile(
		provided(sleeper),
		`config.vm.define "one" do |m| m.vm.network "private_network", type: "dhcp" end`,
		`config.vm.define "two" do |m| m.vm.network "private_network", type: "dhcp" end`,
	))
	h.name = "one"
	h.must("up")
	h.name = "two"
	h.must("up")
	if h.engine.count("POST /networks/create") != 1 {
		t.Error("the network was not shared")
	}
	h.name = "one"
	h.must("destroy")
	if h.engine.network("vgo_network") == nil {
		t.Fatal("the network another machine uses was removed")
	}
	h.name = "two"
	h.must("destroy")
	if h.engine.network("vgo_network") != nil {
		t.Error("the network nobody uses stays")
	}
}

func TestSSH(t *testing.T) {
	h := newHarness(t, vagrantfile(
		`config.vm.provision "shell", inline: "true"`,
		provided(sleeper, `d.has_ssh = true`),
	))
	m := h.must("up")
	if got := published(h.engine.only()); !slices.Equal(got, []string{"127.0.0.1:2222:22/tcp"}) {
		t.Errorf("ports = %q", got)
	}
	if len(h.guest.logins) == 0 || h.guest.secured != 1 || h.guest.closed != 1 || len(h.prov.runs) != 1 {
		t.Fatalf("logins %d, secured %d, closed %d, runs %d",
			len(h.guest.logins), h.guest.secured, h.guest.closed, len(h.prov.runs))
	}
	login := h.guest.logins[0]
	if login.Host != "127.0.0.1" || login.Port != 2222 || login.Username != "vagrant" ||
		!slices.Equal(login.PrivateKeyPaths, []string{"insecure"}) {
		t.Errorf("login = %+v", login)
	}

	// The key vgo gave the machine is the one it then logs in with.
	if err := m.Data().WriteFile(privateKeyFile, []byte("key")); err != nil {
		t.Fatal(err)
	}
	info, err := h.machine().Provider().SSHInfo(t.Context())
	if err != nil || info.PrivateKeyPaths[0] != filepath.Join(m.Data().Dir(), privateKeyFile) {
		t.Errorf("SSHInfo = %+v, %v", info, err)
	}

	// A running machine is provisioned again without touching its login.
	h.must("provision")
	if len(h.prov.runs) != 2 || h.prov.runs[1].Mode != core.ProvisionForced || h.guest.secured != 1 {
		t.Errorf("runs %+v, secured %d", h.prov.runs, h.guest.secured)
	}

	h.must("halt")
	if info, err := h.machine().Provider().SSHInfo(t.Context()); info != nil || err != nil {
		t.Errorf("SSHInfo of a stopped container = %+v, %v", info, err)
	}
	h.must("provision")
	if len(h.prov.runs) != 2 || !h.said("not currently running") {
		t.Error("a stopped container was provisioned")
	}
}

func TestNewContainerHasNoOldKey(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(`d.build_dir = "ctx"`, `d.has_ssh = true`)))
	h.file("ctx/Dockerfile", "FROM alpine\n")
	m := h.must("up")
	if err := m.Data().WriteFile(privateKeyFile, []byte("key")); err != nil {
		t.Fatal(err)
	}
	h.must("reload")
	if _, err := os.Stat(filepath.Join(m.Data().Dir(), privateKeyFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the key of the old container stays: %v", err)
	}
}

func TestSSHNeverAnswers(t *testing.T) {
	h := newHarness(t, vagrantfile(`config.vm.boot_timeout = 1`, provided(sleeper, `d.has_ssh = true`)))
	h.guest.unready = true
	if _, err := h.run("up"); !errors.Is(err, ErrBootTimeout) {
		t.Errorf("up: %v, want ErrBootTimeout", err)
	}
}

func TestWithoutSSH(t *testing.T) {
	h := newHarness(t, vagrantfile(`config.vm.provision "shell", inline: "true"`, provided(sleeper)))
	h.must("up")
	if !h.said("Provisioners will not be run") || len(h.prov.runs) != 0 {
		t.Errorf("runs %d: %s", len(h.prov.runs), h.ui.Text())
	}
	if _, err := h.machine().Provider().SSHInfo(t.Context()); !errors.Is(err, ErrNoSSH) {
		t.Errorf("SSHInfo: %v, want ErrNoSSH", err)
	}
}

func TestRefusedByUp(t *testing.T) {
	for _, tc := range []struct {
		vagrantfile string
		want        error
	}{
		{vagrantfile(), ErrNoImage},
		{vagrantfile(`config.vm.network "public_network"`, provided(sleeper)), ErrPublicNetwork},
		{vagrantfile(`config.vm.synced_folder "x", "/x", type: "rsync"`, provided(sleeper)), ErrSyncedFolder},
		{vagrantfile(`config.vm.synced_folder "x", "/x", owner: "me"`, provided(sleeper)), ErrSyncedFolder},
		{vagrantfile(`config.vm.synced_folder "nowhere", "/x"`, provided(sleeper)), ErrSyncedFolder},
		{vagrantfile(`config.vm.network "private_network", ip: "fd00::5"`, provided(sleeper)), ErrNetwork},
	} {
		h := newHarness(t, tc.vagrantfile)
		if _, err := h.run("up"); !errors.Is(err, tc.want) {
			t.Errorf("%s\n%v, want %v", tc.vagrantfile, err, tc.want)
		}
		if len(h.engine.all()) != 0 {
			t.Errorf("%s\na container was made", tc.vagrantfile)
		}
	}
}

func TestUnsupportedActions(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(sleeper)))
	for _, name := range []action.Name{"suspend", "resume", "snapshot_save", "snapshot_restore", "package"} {
		if _, err := h.run(name); !errors.Is(err, core.ErrUnsupportedAction) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func containers(t *testing.T, h *harness) core.ContainerProvider {
	t.Helper()
	p, ok := h.machine().Provider().(core.ContainerProvider)
	if !ok {
		t.Fatal("not a ContainerProvider")
	}
	return p
}

func TestExecContainer(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(sleeper)))
	if _, err := containers(t, h).ExecContainer(t.Context(), core.ContainerCommand{Command: []string{"id"}}, core.Streams{}); !errors.Is(err, ErrNotRunning) {
		t.Errorf("exec without a container: %v", err)
	}
	h.must("up")
	h.engine.execExit = 5
	var out, errOut bytes.Buffer
	code, err := containers(t, h).ExecContainer(t.Context(),
		core.ContainerCommand{Command: []string{"ls", "-l"}, User: "nobody"},
		core.Streams{Stdout: &out, Stderr: &errOut})
	if err != nil || code != 5 || out.String() != "exec: ls -l\n" || errOut.String() != "to stderr\n" {
		t.Errorf("code %d, err %v, out %q, err %q", code, err, out.String(), errOut.String())
	}
	if h.engine.execUser != "nobody" {
		t.Errorf("user = %q", h.engine.execUser)
	}

	out.Reset()
	if _, err := containers(t, h).ExecContainer(t.Context(),
		core.ContainerCommand{Command: []string{"cat"}, Interactive: true},
		core.Streams{Stdin: strings.NewReader("typed\n"), Stdout: &out}); err != nil || out.String() != "exec: cat\ntyped\n" {
		t.Errorf("input: %q, %v", out.String(), err)
	}

	out.Reset()
	if _, err := containers(t, h).ExecContainer(t.Context(),
		core.ContainerCommand{Command: []string{"sh"}, TTY: true},
		core.Streams{Stdout: &out}); err != nil || out.String() != "exec: sh\n" {
		t.Errorf("tty: %q, %v", out.String(), err)
	}

	attaches := h.engine.count("POST /exec/")
	if code, err := containers(t, h).ExecContainer(t.Context(),
		core.ContainerCommand{Command: []string{"sleep", "9"}, Detach: true}, core.Streams{}); err != nil || code != 0 {
		t.Errorf("detach: %d, %v", code, err)
	}
	if h.engine.count("POST /exec/") != attaches+1 {
		t.Error("detach did not start the command")
	}
}

func TestContainerLogs(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(sleeper)))
	var out bytes.Buffer
	if err := containers(t, h).ContainerLogs(t.Context(), false, core.Streams{Stdout: &out}); err != nil || !h.said("hasn't been created") {
		t.Errorf("logs of nothing: %v", err)
	}
	h.must("up")
	for _, follow := range []bool{false, true} {
		out.Reset()
		err := containers(t, h).ContainerLogs(t.Context(), follow, core.Streams{Stdout: &out})
		if err != nil || out.String() != "hello from the container\n" {
			t.Errorf("follow %v: %q, %v", follow, out.String(), err)
		}
	}
}

func runCommand(req *core.ContainerRun) func(*action.Run) {
	return func(r *action.Run) { core.ContainerRunKey.Set(r, req) }
}

func TestRunCommand(t *testing.T) {
	h := newHarness(t, vagrantfile(
		`config.vm.network "forwarded_port", guest: 80, host: 8080`,
		provided(sleeper, `d.name = "vgo-test-run"`),
	))
	h.must("up")
	own := h.engine.only().id
	h.engine.runExit = 4

	var out, errOut bytes.Buffer
	req := &core.ContainerRun{
		Command: []string{"echo", "hi"},
		Streams: core.Streams{Stdout: &out, Stderr: &errOut}, Remove: true,
	}
	m := h.must("run_command", runCommand(req))
	if req.ExitCode != 4 || out.String() != "ran: echo hi\n" || errOut.String() != "to stderr\n" {
		t.Errorf("code %d, out %q, err %q", req.ExitCode, out.String(), errOut.String())
	}
	if h.engine.only().id != own || m.ID() != own {
		t.Error("the run container was not removed, or took the place of the machine")
	}

	// Without a command the configured one runs, and the container stays.
	req = &core.ContainerRun{Streams: core.Streams{Stdout: &out}}
	h.must("run_command", runCommand(req))
	all := h.engine.all()
	if len(all) != 2 {
		t.Fatalf("containers = %d", len(all))
	}
	run := all[1]
	if !strings.HasPrefix(run.name, "vgo-test-run_") || len(run.host.PortBindings) != 0 || run.config.Labels[labelRun] == "" ||
		!slices.Equal(run.config.Cmd, []string{"sleep", "100"}) {
		t.Errorf("run container = %q %+v %+v", run.name, run.config, run.host)
	}

	req = &core.ContainerRun{Detach: true}
	h.must("run_command", runCommand(req))
	if all = h.engine.all(); len(all) != 3 || !all[2].running {
		t.Error("the detached container does not run")
	}

	h.must("destroy")
	if h.engine.count("DELETE /containers/"+own) != 1 {
		t.Error("destroy did not remove the container of the machine")
	}
}

func TestRunCommandCleansUpAfterAFailure(t *testing.T) {
	h := newHarness(t, vagrantfile(provided(sleeper)))
	h.engine.startError = "no"
	req := &core.ContainerRun{Streams: core.Streams{}}
	if _, err := h.run("run_command", runCommand(req)); err == nil {
		t.Fatal("it worked")
	}
	if len(h.engine.all()) != 0 {
		t.Error("a container that never started was left behind")
	}
}

func TestUsable(t *testing.T) {
	h := newHarness(t, vagrantfile())
	d := Descriptor(h.options())
	if !d.BoxOptional || !d.Parallel || d.Defaultable || d.Name != "docker" {
		t.Errorf("descriptor = %+v", d)
	}
	if err := d.Usable(t.Context()); err != nil {
		t.Errorf("usable: %v", err)
	}
	h = newHarness(t, vagrantfile())
	h.engine.server.Close()
	if err := Descriptor(h.options()).Usable(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("without an engine: %v", err)
	}
}

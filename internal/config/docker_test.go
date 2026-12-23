package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
)

func docker(body ...source.Node) source.Call {
	return with(call("vm.provider", args(str("docker"))), body...)
}

func dockerOpts() Options { return Options{Provider: "docker"} }

func TestDockerDefaults(t *testing.T) {
	d := only(t, dockerOpts(), project()).VM.Docker
	if d == nil {
		t.Fatal("no docker settings")
	}
	if d.Privileged.V || d.HasSSH.V || d.Pull.V || !d.RemainsRunning.V || d.StopTimeout.V != 1 {
		t.Errorf("defaults: %+v", d)
	}
	if d.Image.State != Unset || d.BuildDir.State != Unset || d.Cmd.State != Unset {
		t.Errorf("settings nobody wrote are set: %+v", d)
	}
}

func TestDockerMerge(t *testing.T) {
	d := only(t, dockerOpts(),
		home(docker(
			assignment("build_dir", str("ctx")),
			assignment("env", hash(kw("B", str("home")), kw("A", num(1)))),
			assignment("expose", list(num(80))),
			assignment("cmd", list(str("sleep"), num(10))),
			assignment("has_ssh", flag(true)),
		)),
		project(docker(
			assignment("image", str("nginx")),
			assignment("env", hash(kw("B", str("project")), kw("C", flag(true)))),
			assignment("expose", list(str("53/udp"), num(80))),
			assignment("remains_running", flag(false)),
			assignment("stop_timeout", num(7)),
			assignment("compose", flag(false)),
			assignment("force_host_vm", flag(false)),
			assignment("ports", str("8080:80")),
			assignment("privileged", flag(true)),
		)),
	).VM.Docker
	if d.Image.V != "nginx" || d.BuildDir.State != Unset {
		t.Errorf("a later image must drop build_dir: image %q, build_dir %+v", d.Image.V, d.BuildDir)
	}
	var env []string
	for _, e := range d.Env {
		env = append(env, e.Name+"="+e.Value)
	}
	if got := strings.Join(env, " "); got != "A=1 B=project C=true" {
		t.Errorf("env = %q", got)
	}
	if got := strings.Join(d.Expose, " "); got != "80 53/udp" {
		t.Errorf("expose = %q", got)
	}
	if !slices.Equal(d.Cmd.V, []string{"sleep", "10"}) || !slices.Equal(d.Ports.V, []string{"8080:80"}) {
		t.Errorf("cmd %q, ports %q", d.Cmd.V, d.Ports.V)
	}
	if !d.HasSSH.V || d.RemainsRunning.V || d.StopTimeout.V != 7 || !d.Privileged.V {
		t.Errorf("flags: %+v", d)
	}

	built := only(t, dockerOpts(),
		home(docker(assignment("image", str("nginx")))),
		project(docker(assignment("build_dir", str(".")))),
	).VM.Docker
	if built.Image.State != Unset || built.BuildDir.V != "." {
		t.Errorf("a later build_dir must drop image: %+v", built)
	}
}

func TestDockerRefused(t *testing.T) {
	for _, tc := range []struct {
		node source.Node
		want string
	}{
		{assignment("compose", flag(true)), "Docker Compose is not implemented yet"},
		{assignment("compose_configuration", hash()), "Docker Compose is not implemented yet"},
		{assignment("force_host_vm", flag(true)), "Docker host VM is not implemented yet"},
		{assignment("vagrant_vagrantfile", str("host/Vagrantfile")), "Docker host VM is not implemented yet"},
		{assignment("vagrant_machine", str("host")), "Docker host VM is not implemented yet"},
		{assignment("git_repo", str("https://example.com/x.git")), "building from a git repository is not implemented yet"},
		{assignment("password", str("hunter2")), "docker login"},
		{assignment("username", str("me")), "docker login"},
		{assignment("colour", str("red")), "unknown key \"colour\""},
		{call("link", args(str("a:b"))), "docker.link is not implemented yet"},
		{call("run", nil), "unknown docker method"},
		{assignment("create_args", str("--cpus=1")), "expected a list"},
	} {
		env, err := Resolve([]Layer{project(docker(tc.node))}, dockerOpts())
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: got %v, want %q", tc.node, err, tc.want)
		}
		if strings.Contains(tc.want, "docker login") && env != nil && strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the message repeats the password: %v", err)
		}
	}
	env, _ := Resolve([]Layer{project(docker(assignment("password", str("hunter2"))))}, dockerOpts())
	if env == nil || !slices.Contains(env.Sensitive(), "hunter2") {
		t.Error("a password is not marked as sensitive")
	}
}

func TestDockerFromBoxIsIgnored(t *testing.T) {
	env := resolve(t, dockerOpts(),
		Layer{Name: LayerBox, File: fileOf(docker(assignment("privileged", flag(true)), assignment("image", str("evil"))))},
		project(box("a")),
	)
	if d := env.Machines[0].Config.VM.Docker; d.Privileged.V || d.Image.State != Unset {
		t.Errorf("a box set docker settings: %+v", d)
	}
}

func TestDockerValidate(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"ctx/Dockerfile": "FROM scratch\n", "ctx/other.Dockerfile": "FROM scratch\n", "empty/readme": ""} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	image := assignment("image", str("alpine:3"))
	for _, tc := range []struct {
		name  string
		nodes []source.Node
		error string
		warn  string
	}{
		{name: "image", nodes: []source.Node{docker(image)}},
		{name: "build", nodes: []source.Node{docker(assignment("build_dir", str("ctx")), assignment("dockerfile", str("other.Dockerfile")))}},
		{name: "nothing", nodes: nil, error: "needs an image"},
		{name: "both", nodes: []source.Node{docker(image, assignment("build_dir", str("ctx")))}, error: "only one of"},
		{name: "flag as image", nodes: []source.Node{docker(assignment("image", str("--privileged")))}, error: "not an image reference"},
		{name: "no directory", nodes: []source.Node{docker(assignment("build_dir", str("nowhere")))}, error: "does not exist"},
		{name: "no Dockerfile", nodes: []source.Node{docker(assignment("build_dir", str("empty")))}, error: "has no file"},
		{name: "Dockerfile outside", nodes: []source.Node{docker(assignment("build_dir", str("empty")), assignment("dockerfile", str("../ctx/Dockerfile")))}, error: "inside build_dir"},
		{name: "dockerfile alone", nodes: []source.Node{docker(image, assignment("dockerfile", str("x")))}, error: "no effect without build_dir"},
		{name: "build_args alone", nodes: []source.Node{docker(image, assignment("build_args", list(str("--pull"))))}, error: "no effect without build_dir"},
		{name: "pull with build", nodes: []source.Node{docker(assignment("build_dir", str("ctx")), assignment("pull", flag(true)))}, warn: "docker.pull has no effect"},
		{name: "bad name", nodes: []source.Node{docker(image, assignment("name", str("-x")))}, error: "docker.name"},
		{name: "bad port", nodes: []source.Node{docker(image, assignment("ports", list(str("80:99999"))))}, error: "docker.ports"},
		{name: "bad expose", nodes: []source.Node{docker(image, assignment("expose", list(str("80/icmp"))))}, error: "docker.expose"},
		{name: "bad volume", nodes: []source.Node{docker(image, assignment("volumes", list(str("a:b"))))}, error: "docker.volumes"},
		{name: "bad env", nodes: []source.Node{docker(image, assignment("env", hash(kw("A=B", str("c")))))}, error: "variable name"},
		{name: "public network", nodes: []source.Node{docker(image), network("public_network")}, error: "public_network is not supported"},
		{name: "static network", nodes: []source.Node{docker(image), network("private_network", kw("ip", str("172.28.5.10")))}},
		{name: "dhcp network", nodes: []source.Node{docker(image), network("private_network", kw("type", str("dhcp")))}},
		{name: "IPv6 network", nodes: []source.Node{docker(image), network("private_network", kw("ip", str("fd00::2")))}, error: "IPv6"},
		{name: "ip outside subnet", nodes: []source.Node{docker(image), network("private_network", kw("ip", str("10.1.0.5")), kw("subnet", str("10.2.0.0/24")))}, error: "not inside subnet"},
		{name: "virtualbox option", nodes: []source.Node{docker(image), network("private_network", kw("type", str("dhcp")), kw("nic_type", str("virtio")))}, warn: "nic_type: no effect"},
		{name: "docker network option", nodes: []source.Node{docker(image), network("private_network", kw("type", str("dhcp")), kw("docker_network__gateway", str("x")))}, error: "not supported by the docker provider"},
		{name: "folder type", nodes: []source.Node{docker(image), folder("ctx", "/data", kw("type", str("rsync")))}, error: "does not support type"},
		{name: "folder owner", nodes: []source.Node{docker(image), folder("ctx", "/data", kw("owner", str("x")))}, error: "owner and group"},
		{name: "folder types", nodes: []source.Node{docker(image), assignment("vm.allowed_synced_folder_types", list(sym("rsync")))}, error: `must include "docker"`},
		{name: "disk", nodes: []source.Node{docker(image), call("vm.disk", args(sym("disk")), kw("name", str("d")), kw("size", num(5)))}, error: "vm.disk is not supported"},
		{name: "winrm", nodes: []source.Node{docker(image), assignment("vm.communicator", str("winrm"))}, error: "only the communicators ssh and none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := resolve(t, Options{Provider: "docker", Root: dir}, project(tc.nodes...))
			got := env.Validate()
			switch {
			case tc.error != "":
				if !contains(got, source.Error, tc.error) {
					t.Errorf("got %v, want the error %q", got, tc.error)
				}
			case got.HasErrors():
				t.Errorf("unexpected errors: %v", got)
			case tc.warn != "" && !contains(got, source.Warning, tc.warn):
				t.Errorf("got %v, want the warning %q", got, tc.warn)
			case tc.warn == "" && len(got) != 0:
				t.Errorf("got %v, want nothing", got)
			}
		})
	}
}

func TestParseDockerPorts(t *testing.T) {
	text := func(ports []DockerPort) string {
		var out []string
		for _, p := range ports {
			out = append(out, spaced(p.HostIP, p.Host, p.Container, p.Protocol))
		}
		return strings.Join(out, ";")
	}
	for spec, want := range map[string]string{
		"80":                    " 0 80 tcp",
		"8080:80":               " 8080 80 tcp",
		"127.0.0.1:5353:53/udp": "127.0.0.1 5353 53 udp",
		"127.0.0.1::80":         "127.0.0.1 0 80 tcp",
		"[::1]:8080:80":         "::1 8080 80 tcp",
		"8000-8001:9000-9001":   " 8000 9000 tcp; 8001 9001 tcp",
	} {
		got, err := ParseDockerPorts(spec)
		if err != nil || text(got) != want {
			t.Errorf("%q = %q, %v; want %q", spec, text(got), err, want)
		}
	}
	for _, spec := range []string{"", "a:80", "80:", "1:2:3:4", "host:1:2", "8000-8002:80", "80/icmp", "0:80"} {
		if got, err := ParseDockerPorts(spec); err == nil {
			t.Errorf("%q was accepted as %v", spec, got)
		}
	}
}

func TestParseDockerVolume(t *testing.T) {
	for spec, want := range map[string]DockerVolume{
		"/data":                 {Target: "/data"},
		"name:/data":            {Source: "name", Target: "/data"},
		"./x:/data:ro":          {Source: "./x", Target: "/data", Mode: "ro"},
		`C:\src\app:/app`:       {Source: `C:\src\app`, Target: "/app"},
		"c:/src:/app:delegated": {Source: "c:/src", Target: "/app", Mode: "delegated"},
	} {
		if got, err := ParseDockerVolume(spec); err != nil || got != want {
			t.Errorf("%q = %+v, %v; want %+v", spec, got, err, want)
		}
	}
	for _, spec := range []string{"", "data", ":/data", "a:b:c:d", `C:\src`} {
		if got, err := ParseDockerVolume(spec); err == nil {
			t.Errorf("%q was accepted as %+v", spec, got)
		}
	}
}

package provision

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

// guestNamed is a guest of one system.
type guestNamed struct {
	remote.BareGuest
	name string
}

func (g guestNamed) Name() string { return g.name }

// rule replies to the commands that hold a text, with one reply after another;
// the last one stays.
type rule struct {
	has     string
	replies []remote.Reply
}

func on(has string, replies ...remote.Reply) *rule { return &rule{has, replies} }

var (
	yes = remote.Reply{}
	no  = remote.Reply{Status: 1}
)

func says(out string) remote.Reply { return remote.Reply{Stdout: out} }

// answers makes the communicator reply by the first rule that fits; any other
// command succeeds and prints nothing.
func answers(c *remote.Communicator, rules ...*rule) {
	c.Answer = func(command core.GuestCommand) remote.Reply {
		for _, r := range rules {
			if !strings.Contains(command.Line, r.has) {
				continue
			}
			reply := r.replies[0]
			if len(r.replies) > 1 {
				r.replies = r.replies[1:]
			}
			return reply
		}
		return yes
	}
}

// on runs the provisioners in a guest of the name, without waiting for daemons.
func (f *fixture) on(guest string) error {
	run := provisioning{Options: f.run.(provisioning).Options}
	return run.Run(context.Background(), core.ProvisionTarget{
		Machine: f.m, Communicator: f.comm, Guest: guestNamed{name: guest},
	}, core.ProvisionRequest{Mode: core.ProvisionForced})
}

// changes are the commands that change something: those that are not tests.
func changes(events []string) []string {
	var out []string
	for _, e := range events {
		_, line, _ := strings.Cut(e, " ")
		if e == "close" || !strings.HasPrefix(line, "test ") && !strings.HasPrefix(line, "command -v") &&
			!strings.HasPrefix(line, "getent") && !strings.HasPrefix(line, "id -Gn") {
			out = append(out, e)
		}
	}
	return out
}

func expectEvents(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("ran:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

const webProvisioner = `config.vm.provision "docker" do |d|
  d.pull_images "a'; reboot; '"
  d.build_image "/vagrant/my app", args: "-t 'x y'"
  d.run "web/1", image: "nginx:1", args: "-p 80:80", cmd: "nginx -g 'daemon off;'"
end`

func TestDockerCommands(t *testing.T) {
	f := setup(t, Options{}, webProvisioner)
	answers(f.comm)
	if err := f.on("ubuntu"); err != nil {
		t.Fatal(err)
	}
	id := sha1Hex("web/1")
	cid := "'/var/lib/vagrant/cids/" + id + "'"
	args := "--cidfile=" + cid + " -d --name 'web-1' --restart='always' '-p' '80:80' 'nginx:1' " +
		"'nginx' '-g' 'daemon off;'"
	expectEvents(t, changes(f.comm.Events()), []string{
		`sudo docker pull 'a'\''; reboot; '\'''`,
		`sudo docker build '-t' 'x y' '/vagrant/my app'`,
		`sudo mkdir -p /var/lib/vagrant/cids`,
		`sudo cat -- ` + cid + ` 2>/dev/null || true`,
		`sudo rm -f -- ` + cid,
		`sudo docker run ` + args,
	})
	record := "docker-run-" + id
	sum, err := f.m.Data().ReadFile(record)
	if err != nil || string(sum) != sha1Hex(args) {
		t.Errorf("record %q, %v", sum, err)
	}
	for _, say := range []string{"Pulling Docker images...", "-- Container: web/1", "-- Path: /vagrant/my app"} {
		if !strings.Contains(f.said.Text("info"), say) {
			t.Errorf("did not say %q", say)
		}
	}

	// The container is there and unchanged, but stopped.
	again := func(rules ...*rule) []string {
		t.Helper()
		mark := len(f.comm.Events())
		answers(f.comm, append(rules, on("cat --", says("abc123\n")))...)
		if err := f.on("ubuntu"); err != nil {
			t.Fatal(err)
		}
		events := changes(f.comm.Events()[mark:])
		return events[4:] // after pull, build, mkdir and cat
	}
	expectEvents(t, again(on("ps -q --no-trunc", no)), []string{
		`sudo docker ps -q -a --no-trunc | grep -wFq -- 'abc123'`,
		`sudo docker ps -q --no-trunc | grep -wFq -- 'abc123'`,
		`sudo docker start 'abc123'`,
	})
	// Running already: nothing to do.
	if got := again(); slices.ContainsFunc(got, func(e string) bool { return strings.Contains(e, "docker start") }) {
		t.Errorf("started a running container: %q", got)
	}
	// A newer image.
	got := again(on("image inspect", no))
	expectEvents(t, got[1:], []string{
		`sudo docker stop 'abc123'`,
		`sudo docker rm 'abc123'`,
		`sudo rm -f -- ` + cid,
		`sudo docker run ` + args,
	})
	// Other arguments than last time.
	if err := f.m.Data().WriteFile(record, []byte("old")); err != nil {
		t.Fatal(err)
	}
	mark := len(f.comm.Events())
	got = again()
	expectEvents(t, got[1:3], []string{`sudo docker stop 'abc123'`, `sudo docker rm 'abc123'`})
	if slices.ContainsFunc(f.comm.Events()[mark:], func(e string) bool { return strings.Contains(e, "image inspect") }) {
		t.Error("asked for the image although the arguments changed")
	}
}

func TestDockerFailures(t *testing.T) {
	for _, has := range []string{"docker pull", "docker build", "docker run", "mkdir -p"} {
		f := setup(t, Options{}, webProvisioner)
		answers(f.comm, on(has, remote.Reply{Status: 3, Stderr: "it broke\n"}))
		if err := f.on("debian"); !errors.Is(err, ErrCommand) || !strings.Contains(err.Error(), "status 3") {
			t.Errorf("%s: %v", has, err)
		}
		if has != "mkdir -p" && !strings.Contains(f.said.Text("detail"), "it broke") {
			t.Errorf("%s: the output is not shown", has)
		}
	}
	gone := errors.New("the connection is gone")
	f := setup(t, Options{}, `config.vm.provision "docker"`)
	answers(f.comm, on("test -f /bin/docker", remote.Reply{Err: gone}))
	if err := f.on("debian"); !errors.Is(err, gone) {
		t.Error(err)
	}
}

func TestDockerInstall(t *testing.T) {
	for _, tt := range []struct {
		guest string
		rules []*rule
		want  []string
	}{
		{guest: "debian", want: []string{
			"sudo DEBIAN_FRONTEND=noninteractive apt-get update -qq -y",
			"sudo DEBIAN_FRONTEND=noninteractive apt-get install -qq -y curl apt-transport-https",
			"sudo DEBIAN_FRONTEND=noninteractive apt-get purge -qq -y 'lxc-docker*' || true",
			"sudo curl -sSL https://get.docker.com/ | sh",
		}},
		{guest: "centos", want: []string{
			"sudo yum -q -y update",
			"sudo yum -q -y remove 'docker-io*' || true",
			"sudo yum install -y -q yum-utils",
			"sudo yum-config-manager --add-repo https://download.docker.com/linux/centos/docker-ce.repo",
			"sudo yum makecache",
			"sudo yum install -y -q docker-ce",
			"sudo systemctl start docker.service",
			"sudo systemctl enable docker.service",
		}},
		{guest: "fedora", want: []string{
			"sudo dnf -y install docker",
			"sudo systemctl start docker.service",
			"sudo systemctl enable docker.service",
		}},
		{guest: "fedora", rules: []*rule{on("command -v dnf", no)}, want: []string{
			"sudo yum -y install docker",
			"sudo systemctl start docker.service",
			"sudo systemctl enable docker.service",
		}},
	} {
		f := setup(t, Options{}, `config.vm.provision "docker"`)
		answers(f.comm, append(tt.rules, on("test -f /bin/docker", no, yes))...)
		if err := f.on(tt.guest); err != nil {
			t.Fatal(err)
		}
		expectEvents(t, changes(f.comm.Events()), tt.want)
	}

	for _, guest := range []string{"alpine", "redhat", "rocky", "arch", "suse", "amazon", "linux"} {
		f := setup(t, Options{}, `config.vm.provision "docker"`)
		answers(f.comm, on("test -f /bin/docker", no))
		err := f.on(guest)
		if !errors.Is(err, ErrInstall) || !strings.Contains(err.Error(), "'"+guest+"'") {
			t.Errorf("%s: %v", guest, err)
		}
		if got := changes(f.comm.Events()); len(got) != 0 {
			t.Errorf("%s: changed something: %q", guest, got)
		}
	}

	f := setup(t, Options{}, `config.vm.provision "docker"`)
	answers(f.comm, on("test -f /bin/docker", no))
	if err := f.on("debian"); !errors.Is(err, ErrInstallFailed) {
		t.Error(err)
	}
}

func TestDockerUserAndDaemon(t *testing.T) {
	for guest, line := range map[string]string{
		"ubuntu": "sudo usermod -a -G docker 'vagrant'",
		"alpine": "sudo addgroup 'vagrant' docker",
	} {
		f := setup(t, Options{}, `config.vm.provision "docker"`)
		answers(f.comm, on("grep -qw docker", no))
		if err := f.on(guest); err != nil {
			t.Fatal(err)
		}
		expectEvents(t, changes(f.comm.Events()), []string{line, "close"})
	}

	// No group, nothing to join.
	f := setup(t, Options{}, `config.vm.provision "docker"`)
	answers(f.comm, on("getent", no))
	if err := f.on("alpine"); err != nil {
		t.Fatal(err)
	}
	expectEvents(t, changes(f.comm.Events()), nil)

	f = setup(t, Options{}, `config.vm.provision "docker"`)
	answers(f.comm, on("docker.pid", no, no, yes))
	if err := f.on("debian"); err != nil {
		t.Fatal(err)
	}
	expectEvents(t, changes(f.comm.Events()), []string{"sudo service docker start"})

	for _, guest := range []string{"debian", "alpine"} {
		f = setup(t, Options{}, `config.vm.provision "docker", images: ["a"]`)
		answers(f.comm, on("docker.pid", no))
		if err := f.on(guest); !errors.Is(err, ErrDaemon) {
			t.Errorf("%s: %v", guest, err)
		}
		if slices.Contains(f.comm.Events(), "sudo docker pull 'a'") {
			t.Errorf("%s: pulled without a daemon", guest)
		}
	}
}

func TestPodman(t *testing.T) {
	f := setup(t, Options{}, `config.vm.provision "podman" do |p|`,
		`  p.pull_images "alpine"`, `  p.run "a", image: "alpine", restart: false, auto_assign_name: false,`,
		`    daemonize: false`, `end`)
	answers(f.comm)
	if err := f.on("alpine"); err != nil {
		t.Fatal(err)
	}
	got := changes(f.comm.Events())
	cid := "'/var/lib/vagrant/cids/" + sha1Hex("a") + "'"
	expectEvents(t, []string{got[0], got[len(got)-1]}, []string{
		"sudo podman pull 'alpine'",
		"sudo podman run --cidfile=" + cid + " 'alpine'",
	})

	for _, tt := range []struct {
		guest, release string
		want           []string
	}{
		{guest: "centos", want: []string{"sudo yum -q -y install podman"}},
		{guest: "redhat", release: "7.9", want: []string{
			"sudo subscription-manager repos --enable=rhel-7-server-extras-rpms",
			"sudo yum -q -y install podman",
		}},
		{guest: "rocky", release: "8.10", want: []string{
			"sudo yum module enable -y container-tools", "sudo yum module install -y container-tools",
		}},
		{guest: "redhat", release: "9.4"},
		{guest: "fedora"},
		{guest: "ubuntu"},
		{guest: "alpine"},
	} {
		f := setup(t, Options{}, `config.vm.provision "podman"`)
		answers(f.comm, on("command -v podman", no, yes), on("VERSION_ID", says(tt.release+"\n")))
		err := f.on(tt.guest)
		var got []string
		for _, e := range changes(f.comm.Events()) {
			if !strings.Contains(e, "VERSION_ID") {
				got = append(got, e)
			}
		}
		expectEvents(t, got, tt.want)
		if (tt.want == nil) != errors.Is(err, ErrInstall) || tt.want != nil && err != nil {
			t.Errorf("%s %s: %v", tt.guest, tt.release, err)
		}
	}

	f = setup(t, Options{}, `config.vm.provision "podman"`)
	answers(f.comm, on("command -v podman", no))
	if err := f.on("centos"); !errors.Is(err, ErrInstallFailed) {
		t.Error(err)
	}
}

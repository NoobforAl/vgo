//go:build integration

// The Docker tests run the vgo program against the Docker engine of this
// computer. They make containers, networks and images whose names start with
// "vgo-test-" or that carry the label of their own project, and remove exactly
// those. Run them with:
//
//	go test -tags integration -run '^TestDocker' -v ./test/integration/
package integration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/keys"
)

// The images the tests start from. The first is only used when it is here
// already, the second is pulled and removed again.
const (
	dockerBase = "alpine:3.19"
	dockerPull = "busybox:1.36"
)

// dockerCLI runs the docker program, which the tests use to look at what vgo
// did and to clean up.
func dockerCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	return strings.TrimSpace(strings.ReplaceAll(string(out), "\r", "")), err
}

func dockerOut(t *testing.T, args ...string) string {
	t.Helper()
	out, err := dockerCLI(t, args...)
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// dockerList returns the lines of a docker listing, sorted.
func dockerList(t *testing.T, args ...string) []string {
	t.Helper()
	lines := strings.Fields(dockerOut(t, args...))
	slices.Sort(lines)
	return lines
}

type dockerHost struct {
	containers, images, networks, volumes []string
}

func dockerSnapshot(t *testing.T) dockerHost {
	t.Helper()
	return dockerHost{
		containers: dockerList(t, "ps", "-a", "-q", "--no-trunc"),
		images:     dockerList(t, "image", "ls", "-q", "--no-trunc"),
		networks:   dockerList(t, "network", "ls", "-q", "--no-trunc"),
		volumes:    dockerList(t, "volume", "ls", "-q"),
	}
}

func buildBinary(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "vgo")
	if os.PathSeparator == '\\' {
		binary += ".exe"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "go", "build", "-o", binary, "../../cmd/vgo").CombinedOutput()
	if err != nil {
		t.Fatalf("build vgo: %v\n%s", err, out)
	}
	return binary
}

// dockerProject makes a project directory and removes, when the test ends,
// whatever carries the label of that directory.
func dockerProject(t *testing.T, binary, home string, files map[string]string) *run {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := &run{t: t, binary: binary, project: dir, env: append(os.Environ(), "VGO_HOME="+home, "VAGRANT_LOG=")}
	t.Cleanup(func() {
		if out, err := r.vgo("destroy", "-f"); err != nil {
			t.Errorf("destroy: %v\n%s", err, out)
		}
		// A test that failed half way may have left something behind.
		label := "label=vgo.project=" + dir
		for _, c := range dockerList(t, "ps", "-a", "-q", "--filter", label) {
			t.Logf("removing the container %s left behind", c)
			dockerOut(t, "rm", "-f", "-v", c)
		}
		for _, n := range dockerList(t, "network", "ls", "-q", "--filter", label) {
			t.Logf("removing the network %s left behind", n)
			dockerOut(t, "network", "rm", n)
		}
		for _, i := range slices.Compact(dockerList(t, "image", "ls", "-q", "--no-trunc", "--filter", label)) {
			t.Logf("removing the image %s left behind", i)
			dockerOut(t, "image", "rm", i)
		}
	})
	return r
}

// containerID returns the container vgo recorded for the default machine.
func containerID(t *testing.T, r *run) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.project, ".vgo", "machines", "default", "docker", "id"))
	if err != nil {
		t.Fatalf("read the ID of the machine: %v", err)
	}
	return strings.TrimSpace(string(data))
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
	}
	return strings.TrimSpace(string(data))
}

// sshImage is the smallest image vgo can reach and provision.
func sshImage(t *testing.T) map[string]string {
	t.Helper()
	public, err := keys.InsecurePublicKeys()
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"image/authorized_keys": strings.Join(public, "\n") + "\n",
		"image/Dockerfile": "FROM " + dockerBase + "\n" +
			"RUN apk add --no-cache openssh sudo bash && ssh-keygen -A && \\\n" +
			"    adduser -D -s /bin/bash vagrant && echo 'vagrant:vagrant' | chpasswd && \\\n" +
			"    echo 'vagrant ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/vagrant\n" +
			"COPY authorized_keys /home/vagrant/.ssh/authorized_keys\n" +
			"RUN chown -R vagrant:vagrant /home/vagrant/.ssh && chmod 700 /home/vagrant/.ssh && \\\n" +
			"    chmod 600 /home/vagrant/.ssh/authorized_keys\n" +
			"CMD [\"/usr/sbin/sshd\", \"-D\", \"-e\"]\n",
	}
}

func requireDocker(t *testing.T) {
	t.Helper()
	if _, err := dockerCLI(t, "version"); err != nil {
		t.Skip("Docker is not running")
	}
	if _, err := dockerCLI(t, "image", "inspect", dockerBase); err != nil {
		t.Skip("the image " + dockerBase + " is not here; the tests do not pull it over yours")
	}
}

// TestDockerSSH builds an image with an SSH server and takes a machine through
// its whole life.
func TestDockerSSH(t *testing.T) {
	requireDocker(t)
	before := dockerSnapshot(t)
	suffix := strconv.FormatInt(time.Now().Unix(), 36)
	name, network := "vgo-test-ssh-"+suffix, "vgo-test-net-"+suffix

	files := sshImage(t)
	files["hello.txt"] = "from-host\n"
	files["vol/data"] = "in-the-volume\n"
	files["Vagrantfile"] = `Vagrant.configure("2") do |config|
  config.vm.hostname = "vgo-test-host"
  config.vm.network "private_network", ip: "10.231.57.10", name: "` + network + `"
  config.vm.provision "shell", inline: "cat /vagrant/hello.txt; echo ran >> /home/vagrant/provisioned; hostname"
  config.vm.provider "docker" do |d|
    d.build_dir = "image"
    d.has_ssh = true
    d.name = "` + name + `"
    d.volumes = ["./vol:/vol:ro"]
  end
end
`
	// The cleanup of the project has to run before the last look.
	t.Cleanup(func() {
		after := dockerSnapshot(t)
		if !slices.Equal(after.containers, before.containers) || !slices.Equal(after.networks, before.networks) ||
			!slices.Equal(after.volumes, before.volumes) {
			t.Errorf("Docker has changed:\nbefore %+v\nafter  %+v", before, after)
		}
		t.Logf("images before %d, after %d", len(before.images), len(after.images))
	})
	r := dockerProject(t, buildBinary(t), filepath.Join(t.TempDir(), "home"), files)

	out := r.ok("up", "--provider=docker")
	for _, part := range []string{"Building the image", "Machine booted and ready!", "from-host", "vgo-test-host"} {
		expect(t, out, part)
	}
	first := containerID(t, r)
	expect(t, dockerOut(t, "inspect", "-f", "{{.Name}} {{.Config.Hostname}}", first), "/"+name+" vgo-test-host")
	expect(t, dockerOut(t, "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}", first), "10.231.57.10")
	expect(t, r.ok("status"), "running (docker)")
	expect(t, r.ok("port"), "22 (guest) => ")
	expect(t, r.ok("ssh", "-c", "cat /vol/data; id -un; echo from-guest > /vagrant/from-guest.txt"), "in-the-volume")
	if got := read(t, filepath.Join(r.project, "from-guest.txt")); got != "from-guest" {
		t.Errorf("the synced folder holds %q", got)
	}
	expect(t, r.ok("up"), "already running")
	r.ok("provision")
	if got := r.ok("ssh", "-c", "wc -l < /home/vagrant/provisioned"); !strings.Contains(got, "2") {
		t.Errorf("provisioned %q times, want 2", got)
	}

	r.ok("halt")
	expect(t, r.ok("status"), "stopped (docker)")
	r.ok("up")
	if got := containerID(t, r); got != first {
		t.Errorf("up started %s, want the stopped %s", got, first)
	}
	expect(t, r.ok("ssh", "-c", "echo again"), "again")

	// "reload" builds again and makes the container anew.
	expect(t, r.ok("reload"), "Machine booted and ready!")
	second := containerID(t, r)
	if second == first {
		t.Error("reload kept the container")
	}
	if _, err := dockerCLI(t, "inspect", first); err == nil {
		t.Error("the old container stays")
	}
	expect(t, r.ok("ssh", "-c", "echo new"), "new")

	if out, err := r.vgo("suspend"); err == nil {
		t.Errorf("suspend worked: %s", out)
	}
	r.ok("destroy", "-f")
	expect(t, r.ok("status"), "not created (docker)")
	if _, err := dockerCLI(t, "inspect", second); err == nil {
		t.Error("the container stays")
	}
	if _, err := dockerCLI(t, "network", "inspect", network); err == nil {
		t.Error("the network stays")
	}
	if got := dockerList(t, "image", "ls", "-q", "--filter", "label=vgo.project="+r.project); len(got) != 0 {
		t.Errorf("the built image stays: %v", got)
	}
}

// TestDockerImage pulls an image and uses the commands for containers.
func TestDockerImage(t *testing.T) {
	requireDocker(t)
	name := "vgo-test-image-" + strconv.FormatInt(time.Now().Unix(), 36)
	if _, err := dockerCLI(t, "image", "inspect", dockerPull); err != nil {
		t.Cleanup(func() {
			if out, err := dockerCLI(t, "image", "rm", dockerPull); err != nil {
				t.Logf("remove %s: %v\n%s", dockerPull, err, out)
			}
		})
	}
	r := dockerProject(t, buildBinary(t), filepath.Join(t.TempDir(), "home"), map[string]string{
		"Vagrantfile": `Vagrant.configure("2") do |config|
  config.vm.network "forwarded_port", guest: 80, host: 18573, host_ip: "127.0.0.1"
  config.vm.provider "docker" do |d|
    d.image = "` + dockerPull + `"
    d.name = "` + name + `"
    d.cmd = ["sh", "-c", "echo started-up; exec httpd -f -p 80 -h /vagrant"]
    d.env = { "GREETING" => "hello there" }
    d.stop_timeout = 2
  end
end
`,
		"index.html": "served-by-vgo\n",
	})

	expect(t, r.ok("up", "--provider=docker"), "Container created")
	expect(t, r.ok("docker-logs"), "started-up")
	expect(t, r.ok("docker-exec", "--", "sh", "-c", "echo $GREETING; wget -q -O - http://127.0.0.1/index.html"), "served-by-vgo")
	if out, err := r.vgo("docker-exec", "--", "sh", "-c", "exit 7"); err == nil {
		t.Errorf("a failing command counted as success: %s", out)
	}
	expect(t, r.ok("docker-run", "--", "echo", "one-off"), "one-off")
	if got := dockerList(t, "ps", "-a", "-q", "--filter", "label=vgo.project="+r.project); len(got) != 1 {
		t.Errorf("containers after docker-run: %v", got)
	}
	if out, err := r.vgo("ssh", "-c", "true"); err == nil || !strings.Contains(out, "has_ssh") {
		t.Errorf("ssh without has_ssh: %v\n%s", err, out)
	}
	r.ok("halt")
	r.ok("up")
	expect(t, r.ok("docker-exec", "--", "echo", "back"), "back")
	r.ok("destroy", "-f")
}

// TestDockerArgs checks the two settings the docker program carries out.
func TestDockerArgs(t *testing.T) {
	requireDocker(t)
	name := "vgo-test-args-" + strconv.FormatInt(time.Now().Unix(), 36)
	r := dockerProject(t, buildBinary(t), filepath.Join(t.TempDir(), "home"), map[string]string{
		"ctx/Dockerfile":    "FROM " + dockerBase + "\nARG WORD=none\nRUN echo $WORD > /word\n",
		"ctx/.dockerignore": "left-out\n",
		"Vagrantfile": `Vagrant.configure("2") do |config|
  config.vm.synced_folder ".", "/vagrant", disabled: true
  config.vm.provider "docker" do |d|
    d.build_dir = "ctx"
    d.name = "` + name + `"
    d.cmd = ["sleep", "300"]
    d.build_args = ["--build-arg", "WORD=` + name + `"]
    d.create_args = ["--memory", "64m"]
    d.stop_timeout = 1
  end
end
`,
	})

	r.ok("up", "--provider=docker")
	id := containerID(t, r)
	expect(t, dockerOut(t, "inspect", "-f", "{{.HostConfig.Memory}}", id), "67108864")
	expect(t, dockerOut(t, "exec", id, "cat", "/word"), name)
	r.ok("destroy", "-f")
	if got := dockerList(t, "image", "ls", "-q", "--filter", "label=vgo.project="+r.project); len(got) != 0 {
		t.Errorf("the built image stays: %v", got)
	}
}

// TestDockerParallel brings two machines up at the same time.
func TestDockerParallel(t *testing.T) {
	requireDocker(t)
	name := "vgo-test-pair-" + strconv.FormatInt(time.Now().Unix(), 36)
	machine := func(of string) string {
		return `  config.vm.define "` + of + `" do |m|
    m.vm.provider "docker" do |d|
      d.image = "` + dockerBase + `"
      d.name = "` + name + "-" + of + `"
      d.cmd = ["sleep", "300"]
      d.stop_timeout = 1
    end
  end
`
	}
	r := dockerProject(t, buildBinary(t), filepath.Join(t.TempDir(), "home"), map[string]string{
		"Vagrantfile": "Vagrant.configure(\"2\") do |config|\n" +
			"  config.vm.synced_folder \".\", \"/vagrant\", disabled: true\n" +
			machine("one") + machine("two") + "end\n",
	})

	out := r.ok("up", "--provider=docker")
	for _, part := range []string{"Bringing machine 'one' up", "Bringing machine 'two' up", "Container created"} {
		expect(t, out, part)
	}
	status := r.ok("status")
	if got := strings.Count(status, "running (docker)"); got != 2 {
		t.Errorf("%d machines run, want 2:\n%s", got, status)
	}
	r.ok("destroy", "-f")
	if got := dockerList(t, "ps", "-a", "-q", "--filter", "label=vgo.project="+r.project); len(got) != 0 {
		t.Errorf("containers stay: %v", got)
	}
}

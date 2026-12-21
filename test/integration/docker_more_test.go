//go:build integration

package integration

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// background is a vgo program that runs while the test looks at its output.
type background struct {
	t    *testing.T
	cmd  *exec.Cmd
	mu   sync.Mutex
	out  bytes.Buffer
	done chan error
}

func (b *background) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.out.Write(p)
}

func (b *background) output() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.out.String()
}

// waitFor waits until the output holds the text.
func (b *background) waitFor(text string, limit time.Duration) {
	b.t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if strings.Contains(b.output(), text) {
			return
		}
		select {
		case err := <-b.done:
			b.done <- err
			b.t.Fatalf("vgo ended (%v) before it wrote %q:\n%s", err, text, b.output())
		case <-time.After(200 * time.Millisecond):
		}
	}
	b.t.Fatalf("vgo did not write %q in %s:\n%s", text, limit, b.output())
}

// wait waits until the program ends.
func (b *background) wait(limit time.Duration) error {
	b.t.Helper()
	select {
	case err := <-b.done:
		b.t.Logf("$ vgo %s\n%s", strings.Join(b.cmd.Args[1:], " "), b.output())
		return err
	case <-time.After(limit):
		_ = b.cmd.Process.Kill()
		b.t.Fatalf("vgo did not end in %s:\n%s", limit, b.output())
		return nil
	}
}

// start runs vgo without waiting for it.
func (r *run) start(args ...string) *background {
	r.t.Helper()
	cmd := exec.CommandContext(context.Background(), r.binary, args...)
	cmd.Dir, cmd.Env = r.project, r.env
	b := &background{t: r.t, cmd: cmd, done: make(chan error, 1)}
	cmd.Stdout, cmd.Stderr = b, b
	interruptible(cmd)
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	go func() { b.done <- cmd.Wait() }()
	r.t.Cleanup(func() { _ = cmd.Process.Kill() })
	return b
}

// input runs vgo with the text as its standard input.
func (r *run) input(text string, args ...string) string {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.binary, args...)
	cmd.Dir, cmd.Env, cmd.Stdin = r.project, r.env, strings.NewReader(text)
	out, err := cmd.CombinedOutput()
	r.t.Logf("$ vgo %s < %q\n%s", strings.Join(args, " "), text, out)
	if err != nil {
		r.t.Fatalf("vgo %s: %v", strings.Join(args, " "), err)
	}
	return string(out)
}

// TestDockerSettings uses the settings and commands of the provider that the
// other tests leave out: pull, expose, privileged, auto_correct, a DHCP
// network, a detached run, followed logs and standard input.
func TestDockerSettings(t *testing.T) {
	requireDocker(t)
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	name, network := "vgo-test-settings-"+suffix, "vgo-test-dhcp-"+suffix
	if _, err := dockerCLI(t, "image", "inspect", dockerPull); err != nil {
		t.Cleanup(func() {
			if out, err := dockerCLI(t, "image", "rm", dockerPull); err != nil {
				t.Logf("remove %s: %v\n%s", dockerPull, err, out)
			}
		})
	}
	// A port that is taken, so auto_correct has to pick another one.
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = taken.Close() })
	port := taken.Addr().(*net.TCPAddr).Port

	r := dockerProject(t, buildBinary(t), filepath.Join(t.TempDir(), "home"), map[string]string{
		"Vagrantfile": `Vagrant.configure("2") do |config|
  config.vm.synced_folder ".", "/vagrant", disabled: true
  config.vm.network "forwarded_port", guest: 80, host: ` + strconv.Itoa(port) + `, host_ip: "127.0.0.1", auto_correct: true
  config.vm.network "private_network", type: "dhcp", name: "` + network + `"
  config.vm.provider "docker" do |d|
    d.image = "` + dockerPull + `"
    d.pull = true
    d.name = "` + name + `"
    d.expose = [8125]
    d.privileged = true
    d.cmd = ["sh", "-c", "i=0; while true; do i=$((i+1)); echo tick-$i; sleep 1; done"]
    d.stop_timeout = 1
  end
end
`,
	})

	up := r.ok("up", "--provider=docker")
	expect(t, up, "Container created")
	id := containerID(t, r)
	expect(t, dockerOut(t, "inspect", "-f", "{{.HostConfig.Privileged}}", id), "true")
	expect(t, dockerOut(t, "inspect", "-f", "{{json .Config.ExposedPorts}}", id), `"8125/tcp"`)
	bound := dockerOut(t, "inspect", "-f", `{{(index (index .HostConfig.PortBindings "80/tcp") 0).HostPort}}`, id)
	if bound == strconv.Itoa(port) || bound == "" {
		t.Errorf("auto_correct kept the taken port %d: %q", port, bound)
	}
	expect(t, r.ok("port"), "80 (guest) => "+bound+" (host)")
	address := dockerOut(t, "inspect", "-f", `{{(index .NetworkSettings.Networks "`+network+`").IPAddress}}`, id)
	if net.ParseIP(address) == nil {
		t.Errorf("no address on the DHCP network: %q", address)
	}

	// Followed logs go on until Ctrl-C.
	logs := r.start("docker-logs", "--follow")
	logs.waitFor("tick-", time.Minute)
	seen := strings.Count(logs.output(), "tick-")
	time.Sleep(3 * time.Second)
	if strings.Count(logs.output(), "tick-") <= seen {
		t.Error("the followed logs did not go on")
	}
	if err := interrupt(logs.cmd); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	// As every command, it says it was interrupted.
	if err := logs.wait(30 * time.Second); err == nil || !strings.Contains(logs.output(), "Exiting due to interrupt.") {
		t.Errorf("docker-logs --follow after Ctrl-C: %v", err)
	}

	expect(t, r.input("piped-in\n", "docker-exec", "-i", "--", "cat"), "piped-in")

	started := time.Now()
	r.ok("docker-run", "--detach", "--", "sleep", "60")
	if took := time.Since(started); took > 40*time.Second {
		t.Errorf("docker-run --detach waited %s", took)
	}
	running := dockerList(t, "ps", "-q", "--filter", "label=vgo.project="+r.project)
	if len(running) != 2 {
		t.Errorf("running containers after a detached run: %v", running)
	}
	// As in Vagrant, the one-off container removes itself when it ends; destroy
	// leaves it alone.
	for _, c := range running {
		if c != id[:len(c)] {
			expect(t, dockerOut(t, "inspect", "-f", "{{.HostConfig.AutoRemove}}", c), "true")
		}
	}

	r.ok("destroy", "-f")
	if _, err := dockerCLI(t, "network", "inspect", network); err == nil {
		t.Error("the network stays")
	}
}

// TestDockerInterruptedUp presses Ctrl-C while the image is built: vgo stops,
// leaves no container and the machine is not created.
func TestDockerInterruptedUp(t *testing.T) {
	requireDocker(t)
	name := "vgo-test-interrupt-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	r := dockerProject(t, buildBinary(t), filepath.Join(t.TempDir(), "home"), map[string]string{
		"ctx/Dockerfile": "FROM " + dockerBase + "\nRUN echo slow-step-started && sleep 120\n",
		"Vagrantfile": `Vagrant.configure("2") do |config|
  config.vm.synced_folder ".", "/vagrant", disabled: true
  config.vm.provider "docker" do |d|
    d.build_dir = "ctx"
    d.name = "` + name + `"
    d.cmd = ["sleep", "300"]
  end
end
`,
	})

	up := r.start("up", "--provider=docker")
	up.waitFor("slow-step-started", 3*time.Minute)
	started := time.Now()
	if err := interrupt(up.cmd); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	if err := up.wait(time.Minute); err == nil {
		t.Error("an interrupted up counted as success")
	}
	if took := time.Since(started); took > 30*time.Second {
		t.Errorf("vgo took %s to stop", took)
	}
	expect(t, r.ok("status"), "not created")
	if got := dockerList(t, "ps", "-a", "-q", "--filter", "label=vgo.project="+r.project); len(got) != 0 {
		t.Errorf("containers left: %v", got)
	}
	if _, err := dockerCLI(t, "inspect", name); err == nil {
		t.Error("the container was made")
	}
}

// outboundAddress is the address of this computer on its network.
func outboundAddress(t *testing.T) string {
	t.Helper()
	if address := os.Getenv("VGO_TEST_REMOTE_IP"); address != "" {
		return address
	}
	// UDP sends nothing on connect: this only asks for the route.
	conn, err := net.Dial("udp", "192.0.2.1:9")
	if err != nil {
		t.Skipf("no network address: %v", err)
	}
	defer func() { _ = conn.Close() }()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}

// dindImage runs a Docker engine in a container.
const dindImage = "docker:29-dind"

// TestDockerRemoteEngine reaches a Docker engine over TCP with TLS at the
// network address of this computer, as vgo would one on another computer. The
// engine runs in a container (Docker in Docker) and is removed again.
func TestDockerRemoteEngine(t *testing.T) {
	requireDocker(t)
	address := outboundAddress(t)
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	engine := "vgo-test-dind-" + suffix
	if _, err := dockerCLI(t, "image", "inspect", dindImage); err != nil {
		t.Cleanup(func() { _, _ = dockerCLI(t, "image", "rm", dindImage) })
	}
	// Only this computer's address is published, and the engine asks for a
	// client certificate.
	dockerOut(t, "run", "-d", "--privileged", "--name", engine,
		"-e", "DOCKER_TLS_CERTDIR=/certs", "-e", "DOCKER_TLS_SAN=IP:"+address,
		"-p", address+"::2376", dindImage)
	t.Cleanup(func() { _, _ = dockerCLI(t, "rm", "-f", "-v", engine) })

	certs := t.TempDir()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		if _, err := dockerCLI(t, "exec", engine, "docker", "version"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the engine did not start:\n%s", dockerOut(t, "logs", engine))
		}
		time.Sleep(2 * time.Second)
	}
	for _, file := range []string{"ca.pem", "cert.pem", "key.pem"} {
		dockerOut(t, "cp", engine+":/certs/client/"+file, filepath.Join(certs, file))
	}
	published := dockerOut(t, "port", engine, "2376/tcp")
	_, port, err := net.SplitHostPort(strings.Fields(published)[0])
	if err != nil {
		t.Fatalf("the published port %q: %v", published, err)
	}
	host := "tcp://" + net.JoinHostPort(address, port)

	r := dockerProject(t, buildBinary(t), filepath.Join(t.TempDir(), "home"), map[string]string{
		"Vagrantfile": `Vagrant.configure("2") do |config|
  config.vm.provider "docker" do |d|
    d.image = "` + dockerPull + `"
    d.cmd = ["sleep", "300"]
    d.stop_timeout = 1
  end
end
`,
	})
	r.env = append(r.env, "DOCKER_HOST="+host, "DOCKER_TLS_VERIFY=1", "DOCKER_CERT_PATH="+certs, "DOCKER_CONTEXT=")

	// On Windows the folder of the project is a path the engine cannot use.
	if runtime.GOOS == "windows" {
		if out, err := r.vgo("up", "--provider=docker"); err == nil || !strings.Contains(out, "cannot use the path") {
			t.Fatalf("up with a Windows path on a remote engine: %v", err)
		}
	}
	vagrantfile := filepath.Join(r.project, "Vagrantfile")
	content := strings.Replace(read(t, vagrantfile), `  config.vm.provider "docker" do |d|`,
		"  config.vm.synced_folder \".\", \"/vagrant\", disabled: true\n  config.vm.provider \"docker\" do |d|", 1)
	if err := os.WriteFile(vagrantfile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	r.ok("up", "--provider=docker")
	expect(t, r.ok("status"), "running (docker)")
	expect(t, r.ok("docker-exec", "--", "echo", "on-the-remote-engine"), "on-the-remote-engine")
	inside, err := dockerCLI(t, "exec", engine, "docker", "ps", "-q")
	if err != nil || strings.TrimSpace(inside) == "" {
		t.Errorf("the container does not run on the remote engine: %v %q", err, inside)
	}
	r.ok("destroy", "-f")
	if inside := dockerOut(t, "exec", engine, "docker", "ps", "-a", "-q"); inside != "" {
		t.Errorf("containers left on the remote engine: %q", inside)
	}
}

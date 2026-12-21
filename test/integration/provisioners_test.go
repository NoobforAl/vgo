//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Vagrant installs Docker on Debian, Ubuntu, CentOS and Fedora only, so on the
// Alpine box a shell provisioner installs it, and "docker" uses what is there.
// "ansible_local" installs Ansible itself.
const withProvisioners = `Vagrant.configure("2") do |config|
  config.vm.box = "vgo-test/alpine"

  # The test box turns this folder off in its own Vagrantfile.
  config.vm.synced_folder ".", "/vagrant", disabled: false

  config.vm.provider "virtualbox" do |v|
    v.memory = 1024
  end

  config.vm.provision "shell",
    inline: "apk add --no-cache docker && rc-update add docker default && service docker start"

  config.vm.provision "docker" do |d|
    d.pull_images "alpine:3.19"
    d.build_image "/vagrant/image", args: "-t vgo/test"
    d.run "sleeper", image: "vgo/test", args: "-e 'GREETING=hello; $(false)'", cmd: "sleep 3600"
  end

  config.vm.provision "ansible_local" do |a|
    a.playbook = "site.yml"
    a.verbose = true
    a.sensitive = true
    a.extra_vars = { greeting: "it's \"quoted\"; $(false)", password: "s3cr3t-w0rd" }
    a.groups = { "web" => ["default"], "web:vars" => { "colour" => "green" } }
    a.host_vars = { "default" => { "animal" => "wild boar" } }
  end
end
`

const playbook = `- hosts: all
  gather_facts: false
  tasks:
    - ansible.builtin.copy:
        dest: /home/vagrant/ansible.txt
        content: "{{ greeting }}|{{ password }}|{{ animal }}|{{ colour }}|{{ group_names | join(',') }}\n"
`

// apkMirror makes the guest install packages from VGO_TEST_APK_MIRROR, such as
// https://mirror.example/alpine, when it is set. The test installs Docker and
// Ansible, about 40 packages, which takes long over a slow line.
func apkMirror(vagrantfile string) string {
	mirror := strings.TrimRight(os.Getenv("VGO_TEST_APK_MIRROR"), "/")
	if mirror == "" {
		return vagrantfile
	}
	line := `  config.vm.provision "shell", inline: "sed -i -E 's#^https?://[^ ]+/alpine/#` + mirror + `/#' /etc/apk/repositories"` + "\n\n"
	return strings.Replace(vagrantfile, `  config.vm.provision "shell",`, line+`  config.vm.provision "shell",`, 1)
}

func TestVirtualBoxProvisioners(t *testing.T) {
	r, _ := start(t)
	write := func(name, content string) {
		path := filepath.Join(r.project, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// "init" wrote the HCL file.
	if err := os.Remove(filepath.Join(r.project, "Vagrantfile.hcl")); err != nil {
		t.Fatal(err)
	}
	write("Vagrantfile", apkMirror(withProvisioners))
	write("image/Dockerfile", "FROM alpine:3.19\nRUN echo built-by-vgo > /built\n")
	write("site.yml", playbook)
	guest := func(line string) string {
		t.Helper()
		return r.ok("ssh", "-c", line)
	}
	// What the provisioners must have left.
	provisioned := func() {
		t.Helper()
		expect(t, guest("docker ps --format '{{.Names}} {{.Image}}'"), "sleeper vgo/test")
		expect(t, guest("docker exec sleeper sh -c 'cat /built; echo \"$GREETING\"'"), "built-by-vgo")
		expect(t, guest("docker exec sleeper sh -c 'echo \"$GREETING\"'"), "hello; $(false)")
		expect(t, guest("cat /home/vagrant/ansible.txt"), `it's "quoted"; $(false)|s3cr3t-w0rd|wild boar|green|web`)
	}
	secretKept := func(out string) {
		t.Helper()
		if strings.Contains(out, "s3cr3t-w0rd") {
			t.Error("the output shows the sensitive variable")
		}
	}

	r.ok("validate")
	up := r.ok("up")
	expect(t, up, "-- Image: alpine:3.19")
	expect(t, up, "-- Container: sleeper")
	expect(t, up, "Installing Ansible...")
	expect(t, up, "PLAY RECAP")
	secretKept(up)
	provisioned()
	// "docker" runs without sudo for the login user.
	expect(t, guest("id -Gn"), "docker")
	first := guest("docker inspect --format '{{.Id}}' sleeper")

	again := r.ok("provision")
	secretKept(again)
	provisioned()
	if strings.Contains(again, "Installing Ansible...") || strings.Contains(again, "Restarting the container") {
		t.Error("a second run installed or restarted what was there")
	}
	if second := guest("docker inspect --format '{{.Id}}' sleeper"); second != first {
		t.Errorf("the container was made again: %q, then %q", first, second)
	}

	// A stopped container is started, and a changed one is made again.
	guest("docker stop -t 1 sleeper")
	r.ok("provision", "--provision-with", "docker")
	provisioned()
	write("Vagrantfile", apkMirror(strings.Replace(withProvisioners, "sleep 3600", "sleep 3601", 1)))
	expect(t, r.ok("provision", "--provision-with", "docker"), "Restarting the container")
	provisioned()
	if third := guest("docker inspect --format '{{.Id}}' sleeper"); third == first {
		t.Error("the container was not made again")
	}

	r.ok("destroy", "--force")
	expect(t, r.ok("status"), "not created")
}

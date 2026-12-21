//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const debianBox = "vgo-test/debian"

// debianFile is the Debian test box: VGO_TEST_DEBIAN_BOX, else generic/debian12
// 4.3.12 kept in testboxes/ (not in git).
func debianFile() string {
	if box := os.Getenv("VGO_TEST_DEBIAN_BOX"); box != "" {
		return box
	}
	return filepath.Join("..", "..", "testboxes", "generic-debian12-4.3.12", "virtualbox-amd64.box")
}

// The guest is not Alpine: vgo sets its hostname and network, mounts the
// folder, the docker and ansible_local provisioners install what they need
// with the commands for Debian, and podman uses what a shell provisioner installed.
const onDebian = `
  config.vm.hostname = "vgo-debian"
  config.vm.network "private_network", ip: "192.168.56.79"
  config.vm.synced_folder ".", "/vagrant", disabled: false

  config.vm.provider "virtualbox" do |v|
    v.memory = 1024
  end

  # The box names public DNS servers, which some networks block, such as the
  # one these tests were written on. VirtualBox's NAT answers instead.
  config.vm.provision "shell", inline: "printf 'nameserver 10.0.2.3\\n' > /etc/resolv.conf"

  config.vm.provision "docker" do |d|
    d.pull_images "alpine:3.19"
    d.run "sleeper", image: "alpine:3.19", cmd: "sleep 3600"
  end

  # vgo installs Podman only where Vagrant does without the Kubic repository.
  config.vm.provision "shell", inline: "DEBIAN_FRONTEND=noninteractive apt-get install -y -q podman"

  config.vm.provision "podman" do |p|
    p.pull_images "docker.io/library/alpine:3.19"
  end

  config.vm.provision "ansible_local" do |a|
    a.playbook = "site.yml"
    a.extra_vars = { greeting: "from ansible" }
  end`

const debianPlaybook = `- hosts: all
  gather_facts: false
  tasks:
    - ansible.builtin.copy:
        dest: /home/vagrant/ansible.txt
        content: "{{ greeting }}\n"
`

func TestVirtualBoxDebian(t *testing.T) {
	box := debianFile()
	if _, err := os.Stat(box); err != nil {
		t.Skipf("no Debian test box: %v", err)
	}
	r, vboxmanage := startWith(t, box, debianBox)
	before := hostNetworks(t, vboxmanage)
	t.Cleanup(func() {
		if after := hostNetworks(t, vboxmanage); before != after {
			t.Errorf("the host networks changed:\nbefore\n%s\nafter\n%s", before, after)
		}
	})
	r.boxVagrantfile(debianBox, onDebian)
	if err := os.WriteFile(filepath.Join(r.project, "site.yml"), []byte(debianPlaybook), 0o600); err != nil {
		t.Fatal(err)
	}
	guest := func(line string) string {
		t.Helper()
		return r.ok("ssh", "-c", line)
	}
	// What must hold after every boot.
	booted := func() {
		t.Helper()
		expect(t, guest("hostname"), "vgo-debian")
		expect(t, guest("ip -4 addr show"), "192.168.56.79")
		expect(t, guest("cat /vagrant/site.yml"), "ansible.builtin.copy")
	}

	r.ok("validate")
	up := r.ok("up")
	expect(t, up, "Installing Ansible...")
	booted()
	expect(t, guest("grep -h ^ID= /etc/os-release"), "debian")
	expect(t, guest("sudo docker ps --format '{{.Names}} {{.Image}}'"), "sleeper alpine:3.19")
	expect(t, guest("sudo podman images --format '{{.Repository}}:{{.Tag}}'"), "alpine:3.19")
	expect(t, guest("cat /home/vagrant/ansible.txt"), "from ansible")

	// Nothing is installed a second time.
	again := r.ok("provision")
	if strings.Contains(again, "Installing Ansible...") {
		t.Error("a second run installed Ansible again")
	}

	r.ok("halt")
	expect(t, r.ok("status"), "poweroff")
	r.ok("up")
	booted()

	r.ok("destroy", "--force")
	expect(t, r.ok("status"), "not created")
}

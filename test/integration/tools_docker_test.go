//go:build integration

package integration

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/keys"
)

// The tests of the chef, puppet, salt and cfengine provisioners install the real
// programs from the internet in a Debian container, which takes minutes. They
// need this image and do not pull it.
const debianBase = "debian:12"

// toolMachine returns a project whose machine is a Debian container with an SSH
// server. packages are installed when its image is built.
func toolMachine(t *testing.T, packages string, files map[string]string, provisioners string) *run {
	t.Helper()
	requireDocker(t)
	if _, err := dockerCLI(t, "image", "inspect", debianBase); err != nil {
		t.Skip("the image " + debianBase + " is not here")
	}
	public, err := keys.InsecurePublicKeys()
	if err != nil {
		t.Fatal(err)
	}
	files["image/authorized_keys"] = strings.Join(public, "\n") + "\n"
	files["image/Dockerfile"] = "FROM " + debianBase + "\n" +
		"RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends " +
		"openssh-server sudo curl ca-certificates procps " + packages + " && mkdir -p /run/sshd && \\\n" +
		"    useradd -m -s /bin/bash vagrant && echo 'vagrant ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/vagrant\n" +
		"COPY --chown=vagrant:vagrant authorized_keys /home/vagrant/.ssh/authorized_keys\n" +
		"RUN chown vagrant:vagrant /home/vagrant/.ssh && chmod 700 /home/vagrant/.ssh && " +
		"chmod 600 /home/vagrant/.ssh/authorized_keys\n" +
		"CMD [\"/usr/sbin/sshd\", \"-D\", \"-e\"]\n"
	files["Vagrantfile"] = `Vagrant.configure("2") do |config|
  config.vm.hostname = "vgo-tools"
  config.vm.provider "docker" do |d|
    d.build_dir = "image"
    d.has_ssh = true
    d.create_args = ["--cpus", "2", "--memory", "2g"]
    d.name = "vgo-agent-tools-` + strconv.FormatInt(time.Now().UnixNano(), 36) + `"
  end
` + provisioners + "\nend\n"
	return dockerProject(t, buildBinary(t), filepath.Join(t.TempDir(), "home"), files)
}

// inGuest is the output of a command that root runs in the machine.
func inGuest(r *run, command string) string {
	r.t.Helper()
	return r.ok("ssh", "-c", "sudo sh -c '"+command+"'")
}

func recipe(file string) string {
	return "file '/root/" + file + "' do\n  content \"#{node['greeting']} from " + file + "\"\nend\n"
}

func TestDockerChef(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	validation := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	r := toolMachine(t, "", map[string]string{
		"cookbooks/solo/metadata.rb":        "name 'solo'\nversion '1.0.0'\n",
		"cookbooks/solo/recipes/default.rb": recipe("solo") + "file('/root/secret') { content IO.read(Chef::Config[:encrypted_data_bag_secret]) }\n",
		"cookbooks/zero/metadata.rb":        "name 'zero'\nversion '1.0.0'\n",
		"cookbooks/zero/recipes/default.rb": recipe("zero"),
		"roles/web.json":                    `{"name": "web", "chef_type": "role", "json_class": "Chef::Role", "run_list": ["recipe[solo]"]}`,
		"nodes/README":                      "nodes go here\n",
		"bag-secret":                        "the-secret-of-the-data-bag",
		"validation.pem":                    string(validation),
	}, `
  config.vm.provision "solo", type: "chef_solo" do |chef|
    chef.product = "cinc"
    chef.roles_path = "roles"
    chef.add_role "web"
    chef.json = { "greeting" => "it's" }
    chef.encrypted_data_bag_secret_key_path = "bag-secret"
  end
  config.vm.provision "zero", type: "chef_zero" do |chef|
    chef.product = "cinc"
    chef.nodes_path = "nodes"
    chef.add_recipe "zero"
    chef.json = { "greeting" => "hello" }
  end
  config.vm.provision "apply", type: "chef_apply", product: "cinc", recipe: "file('/root/apply') { content 'applied' }"
  config.vm.provision "server", type: "shell", run: "never", inline: <<-SHELL
    setsid /opt/cinc/embedded/bin/cinc-zero --host 127.0.0.1 --port 8900 >/tmp/zero.log 2>&1 </dev/null &
    for i in $(seq 60); do curl -s http://127.0.0.1:8900/ >/dev/null && exit 0; sleep 1; done
    cat /tmp/zero.log; exit 1
  SHELL
  config.vm.provision "client", type: "chef_client", run: "never" do |chef|
    chef.product = "cinc"
    chef.chef_server_url = "http://127.0.0.1:8900"
    chef.validation_key_path = "validation.pem"
    chef.node_name = "vgo-node"
    chef.json = { "greeting" => "kept by the server" }
  end
  config.vm.provision "broken", type: "chef_apply", run: "never", product: "cinc", recipe: "raise 'on purpose'"
  config.vm.provision "licensed", type: "chef_solo", run: "never"`)
	out := r.ok("up", "--provider=docker")
	expect(t, out, "Installing cinc (latest)")
	if strings.Contains(out, "the-secret-of-the-data-bag") {
		t.Error("the secret was shown")
	}
	expect(t, inGuest(r, "cat /root/solo /root/zero /root/apply"), "it's from solohello from zeroapplied")
	expect(t, inGuest(r, "cat /root/secret"), "the-secret-of-the-data-bag")
	expect(t, inGuest(r, "ls /tmp/vagrant-chef"), "solo.rb")
	if got := inGuest(r, "ls /tmp/vagrant-chef"); strings.Contains(got, "encrypted_data_bag_secret_key") {
		t.Errorf("the secret stays: %s", got)
	}

	r.ok("provision", "--provision-with", "server")
	r.ok("provision", "--provision-with", "client")
	expect(t, inGuest(r, "curl -s http://127.0.0.1:8900/nodes/vgo-node"), "kept by the server")
	expect(t, inGuest(r, "ls -l /etc/chef/client.pem"), "-rw-------")

	out, err = r.vgo("provision", "--provision-with", "broken")
	if err == nil {
		t.Error("a recipe that fails is a success")
	}
	expect(t, out, "on purpose")
	out, err = r.vgo("provision", "--provision-with", "licensed")
	if err == nil {
		t.Error("Chef without a license is a success")
	}
	expect(t, out, `product = "cinc"`)
}

func TestDockerPuppet(t *testing.T) {
	r := toolMachine(t, "puppet-agent", map[string]string{
		"manifests/default.pp": "include web\nfile { '/root/fact': content => $facts['greeting'] }\n" +
			"file { '/root/hiera': content => lookup('colour') }\n",
		"modules/web/manifests/init.pp": "class web { file { '/root/module': content => 'from a module' } }\n",
		"hiera.yaml":                    "version: 5\nhierarchy:\n  - name: common\n    datadir: /vagrant/hiera\n    path: common.yaml\n    data_hash: yaml_data\n",
		"hiera/common.yaml":             "colour: blue\n",
		"envs/test/environment.conf":    "manifest = site.pp\n",
		"envs/test/site.pp":             "file { '/root/env': content => \"${environment} ${facts['deep']['list'][1]}\" }\n",
		"broken/default.pp":             "exec { '/bin/false': }\n",
	}, `
  config.vm.provision "puppet", module_path: "modules", hiera_config_path: "hiera.yaml", facter: { "greeting" => "it's" }
  config.vm.provision "env", type: "puppet", environment_path: "envs", environment: "test",
    structured_facts: true, facter: { "deep" => { "list" => ["a", "b"] } }
  config.vm.provision "broken", type: "puppet", run: "never", manifests_path: "broken"`)
	r.ok("up", "--provider=docker")
	expect(t, inGuest(r, "cat /root/fact /root/module /root/hiera /root/env"), "it'sfrom a modulebluetest b")
	// A run that changes nothing is fine as well.
	r.ok("provision")
	if out, err := r.vgo("provision", "--provision-with", "broken"); err == nil {
		t.Errorf("a manifest that fails is a success: %s", out)
	}
}

// TestDockerPuppetServer runs the agent against a server in the same machine.
func TestDockerPuppetServer(t *testing.T) {
	files := map[string]string{}
	r := toolMachine(t, "puppet-agent puppetserver", files, `
  config.vm.provision "server", type: "shell", inline: <<-SHELL
    set -e
    grep -q puppet.test /etc/hosts || echo "127.0.0.1 puppet.test" >> /etc/hosts
    puppet config set --section server autosign true
    puppet config set --section server certname puppet.test
    mkdir -p /etc/puppet/code/environments/production/manifests
    echo 'file { "/root/agent": content => "$trusted[certname] $facts[greeting]" }' |
      sed 's/\\$trusted\\[certname\\]/${trusted["certname"]}/; s/\\$facts\\[greeting\\]/${facts["greeting"]}/' \\
      > /etc/puppet/code/environments/production/manifests/site.pp
    chown -R puppet:puppet /etc/puppet/code
    sed -i 's/-Xms[0-9]*[gm]/-Xms512m/; s/-Xmx[0-9]*[gm]/-Xmx512m/' /etc/default/puppetserver
    setsid puppetserver foreground >/tmp/server.log 2>&1 </dev/null &
    for i in $(seq 150); do
      curl -sk https://puppet.test:8140/status/v1/simple | grep -q running && exit 0
      sleep 2
    done
    tail -50 /tmp/server.log; exit 1
  SHELL
  config.vm.provision "agent", type: "puppet_server" do |p|
    p.puppet_server = "puppet.test"
    p.puppet_node = "node.test"
    p.options = "--verbose"
    p.facter = { "greeting" => "it's" }
  end
  config.vm.provision "with-key", type: "puppet_server", run: "never" do |p|
    p.puppet_server = "puppet.test"
    p.puppet_node = "node.test"
    p.client_cert_path = "cert.pem"
    p.client_private_key_path = "key.pem"
    p.facter = { "greeting" => "by key" }
  end`)
	for _, name := range []string{"cert.pem", "key.pem"} { // filled below, from the machine
		if err := os.WriteFile(filepath.Join(r.project, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.ok("up", "--provider=docker")
	expect(t, inGuest(r, "cat /root/agent"), "node.test it's")

	inGuest(r, `d=$(puppet config print ssldir --section agent); cp $d/certs/node.test.pem /vagrant/cert.pem; `+
		`cp $d/private_keys/node.test.pem /vagrant/key.pem; chmod 644 /vagrant/*.pem; rm $d/certs/node.test.pem $d/private_keys/node.test.pem`)
	r.ok("provision", "--provision-with", "with-key")
	expect(t, inGuest(r, "cat /root/agent"), "node.test by key")
}

func TestDockerSalt(t *testing.T) {
	files := map[string]string{
		"minion.conf": "master: 127.0.0.1\nfile_client: local\nfile_roots:\n  base:\n    - /vagrant/states\n" +
			"pillar_roots:\n  base:\n    - /vagrant/pillar\n",
		"master.conf":     "file_roots:\n  base:\n    - /vagrant/states\n",
		"states/top.sls":  "base:\n  '*':\n    - web\n",
		"states/web.sls":  "/root/state:\n  file.managed:\n    - contents: {{ pillar.get('greeting', 'none') | yaml_dquote }}\n",
		"states/orch.sls": "all:\n  salt.function:\n    - name: cmd.run\n    - tgt: '*'\n    - arg:\n      - echo orchestrated > /root/orch\n",
		"broken.conf":     "file_client: local\nfile_roots:\n  base:\n    - /vagrant/broken\n",
		"broken/top.sls":  "base:\n  '*':\n    - bad\n",
		"broken/bad.sls":  "/bin/false:\n  cmd.run\n",
	}
	r := toolMachine(t, "", files, `
  config.vm.provision "salt", run: "once" do |salt|
    salt.masterless = true
    salt.minion_config = "minion.conf"
    salt.minion_id = "vgo-minion"
    salt.run_highstate = true
    salt.run_service = false
    salt.log_level = "warning"
    salt.pillar({ "greeting" => "it's" })
  end
  config.vm.provision "broken", type: "salt", run: "never", masterless: true, minion_config: "broken.conf",
    run_highstate: true, run_service: false, log_level: "warning"
  config.vm.provision "master", type: "salt", run: "never" do |salt|
    salt.install_master = true
    salt.master_config = "master.conf"
    salt.minion_json_config = { "master" => "127.0.0.1" }
    salt.minion_id = "vgo-minion"
    salt.minion_key = "minion.pem"
    salt.minion_pub = "minion.pub"
    salt.seed_master = { "vgo-minion" => "minion.pub" }
    salt.run_service = false
  end
  config.vm.provision "daemons", type: "shell", run: "never", inline: <<-SHELL
    salt-master -d && salt-minion -d
  SHELL
  config.vm.provision "alone", type: "salt", run: "never", install_master: true, no_minion: true,
    orchestrations: ["orch"], run_service: false
  config.vm.provision "highstate", type: "salt", run: "never" do |salt|
    salt.install_master = true
    salt.seed_master = { "vgo-minion" => "minion.pub" }
    salt.run_service = false
    salt.run_highstate = true
    salt.orchestrations = ["orch"]
    salt.verbose = true
    salt.pillar({ "greeting" => "by the master" })
    salt.log_level = "warning"
  end`)
	// A pair for the minion, which the project has beforehand.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, block := range map[string]*pem.Block{
		"minion.pem": {Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)},
		"minion.pub": {Type: "PUBLIC KEY", Bytes: public},
	} {
		if err := os.WriteFile(filepath.Join(r.project, name), pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	expect(t, r.ok("up", "--provider=docker"), "Bootstrapping Salt")
	expect(t, inGuest(r, "cat /root/state /etc/salt/minion_id"), "it's\nvgo-minion")
	if out, err := r.vgo("provision", "--provision-with", "broken"); err == nil {
		t.Errorf("a state that fails is a success: %s", out)
	}
	r.ok("provision", "--provision-with", "master")
	expect(t, inGuest(r, "ls -l /etc/salt/pki/minion/minion.pem"), "-r--------")
	if out, err := r.vgo("provision", "--provision-with", "alone"); err == nil {
		t.Errorf("a master that does not run is a success: %s", out)
	}
	r.ok("provision", "--provision-with", "daemons")
	r.ok("provision", "--provision-with", "highstate")
	expect(t, inGuest(r, "cat /root/state /root/orch"), "by the master\norchestrated")
	if got := inGuest(r, "ls /tmp"); strings.Contains(got, "vgo.") {
		t.Errorf("the keys stay: %s", got)
	}
}

func TestDockerCFEngine(t *testing.T) {
	r := toolMachine(t, "", map[string]string{
		"one.cf":                       "bundle agent main\n{\n  files:\n    site::\n      \"/root/single\" create => \"true\", content => \"single run\";\n}\n",
		"bad.cf":                       "bundle agent main { files: \n",
		"files/masterfiles/vgo-marker": "copied\n",
	}, `
  config.vm.provision "single", type: "cfengine", mode: "single_run", run_file: "one.cf", classes: ["site"]
  config.vm.provision "bad", type: "cfengine", run: "never", mode: "single_run", run_file: "bad.cf"
  config.vm.provision "hub", type: "cfengine", am_policy_hub: true, files_path: "files"`)
	out := r.ok("up", "--provider=docker")
	for _, part := range []string{"Installing CFEngine", "Auto-detected the address", "completed successfully"} {
		expect(t, out, part)
	}
	expect(t, inGuest(r, "cat /root/single /var/cfengine/masterfiles/vgo-marker"), "single runcopied")
	expect(t, inGuest(r, "test -s /var/cfengine/policy_server.dat && echo there"), "there")
	expect(t, r.ok("provision", "--provision-with", "hub"), "Not bootstrapping")
	if out, err := r.vgo("provision", "--provision-with", "bad"); err == nil {
		t.Errorf("a policy with mistakes is a success: %s", out)
	}
}

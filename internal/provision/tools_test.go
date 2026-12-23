package provision

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/download"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

const (
	key       = "-----BEGIN KEY-----\nc2VjcmV0LWtleS1kYXRh\n-----END KEY-----\n"
	keySecret = "c2VjcmV0LWtleS1kYXRh"
)

// toolSetup is setup in a project that has files.
func toolSetup(t *testing.T, files map[string]string, o Options, lines ...string) *fixture {
	t.Helper()
	h := harness.New(t, vagrantfile(lines...))
	for name, content := range files {
		h.Write(name, content)
	}
	m, said := remote.Machine(t, h, "fake")
	o.Platform, o.Scrubber = h.Platform(), h.Scrubber
	return &fixture{h: h, m: m, said: said, comm: &remote.Communicator{}, guest: &remote.Guest{}, run: New(o)}
}

// tempDirs answers the commands that make a temporary directory.
func tempDirs() *rule { return on("mktemp -d", says("/tmp/T\n")) }

var installLine = regexp.MustCompile(`install -m (\d+) -o 0 -g 0 -- '/tmp/T/file' '([^']+)'`)

type placedFile struct{ mode, content string }

// placedFiles are the files that belong to root, by their path in the machine.
func placedFiles(f *fixture) map[string]placedFile {
	out := map[string]placedFile{}
	uploads := f.comm.Uploads()
	for _, e := range f.comm.Events() {
		if m := installLine.FindStringSubmatch(e); m != nil {
			out[m[2]] = placedFile{m[1], string(uploads[len(out)].Content)}
		}
	}
	return out
}

// runs are the commands of the machine that hold a text.
func runs(f *fixture, text string) []string {
	var out []string
	for _, e := range f.comm.Events() {
		if strings.Contains(e, text) {
			out = append(out, e)
		}
	}
	return out
}

func expectOne(t *testing.T, f *fixture, text, want string) {
	t.Helper()
	if got := runs(f, text); len(got) != 1 || got[0] != want {
		t.Errorf("ran:\n%s\nwant:\n%s", strings.Join(got, "\n"), want)
	}
}

func TestChefSolo(t *testing.T) {
	f := toolSetup(t, map[string]string{"secret": key, "cookbooks/a/x": ""}, Options{},
		`config.vm.provision "chef_solo" do |c|`,
		`  c.add_recipe "it's"`, `  c.json = { "port" => 80 }`, `  c.node_name = "o'n\\e"`,
		`  c.encrypted_data_bag_secret_key_path = "secret"`, `  c.arguments = "-L '/a b'"`, `  c.binary_env = "A='x y'"`,
		`end`)
	answers(f.comm, tempDirs())
	if err := f.on("ubuntu"); err != nil {
		t.Fatal(err)
	}
	files := placedFiles(f)
	config := files["/tmp/vagrant-chef/solo.rb"]
	for _, line := range []string{
		`node_name 'o\'n\\e'`, "log_level :info", `encrypted_data_bag_secret '/tmp/vagrant-chef/encrypted_data_bag_secret_key'`,
		`/cookbooks', '/tmp/vagrant-chef/cookbooks']`,
	} {
		if !strings.Contains(config.content, line) {
			t.Errorf("no %q in:\n%s", line, config.content)
		}
	}
	if got := files["/tmp/vagrant-chef/dna.json"]; got.mode != "0600" || !strings.Contains(got.content, `"port": 80`) ||
		!strings.Contains(got.content, `"recipe[it's]"`) {
		t.Errorf("dna.json: %+v", got)
	}
	if got := files["/tmp/vagrant-chef/encrypted_data_bag_secret_key"]; got.mode != "0600" || got.content != key {
		t.Errorf("the secret: %+v", got)
	}
	expectOne(t, f, "--json-attributes", `sudo A='x y' 'chef-solo' '--config' '/tmp/vagrant-chef/solo.rb' `+
		`'--json-attributes' '/tmp/vagrant-chef/dna.json' '--log_level' 'info' '--no-color' '--force-formatter' `+
		`'-L' '/a b' </dev/null`)
	last := f.comm.Events()[len(f.comm.Events())-1]
	if last != "sudo rm -rf -- '/tmp/vagrant-chef/encrypted_data_bag_secret_key' '/tmp/vagrant-chef/validation.pem'" {
		t.Errorf("the keys stay: %s", last)
	}
	if got := f.h.Scrubber.Scrub("x " + keySecret); strings.Contains(got, keySecret) {
		t.Error("the key is not masked")
	}
}

func TestChefFailures(t *testing.T) {
	missing := on("test -x '/opt/chef", no)
	for _, tt := range []struct {
		name, line string
		rules      []*rule
		want       error
		say        string
	}{
		{"no license", `config.vm.provision "chef_solo"`, []*rule{missing}, ErrChefLicense, `product = "cinc"`},
		{"not accepted", `config.vm.provision "chef_solo", attempts: 3`,
			[]*rule{on("--json-attributes", remote.Reply{Status: 172})}, ErrChefConverge, "CHEF_LICENSE=accept"},
		{"not found", `config.vm.provision "chef_solo", install: false`, []*rule{on("command -v 'chef-solo'", no)},
			ErrToolMissing, "binary_path"},
		{"the installer fails", `config.vm.provision "chef_solo", product: "cinc"`,
			[]*rule{on("test -x '/opt/cinc", no), on("install.sh", no)}, ErrCommand, "install cinc"},
		{"the installer lies", `config.vm.provision "chef_solo", product: "cinc"`,
			[]*rule{on("test -x '/opt/cinc", no)}, ErrInstallFailed, "cinc"},
		{"a missing folder", `config.vm.provision "chef_solo", cookbooks_path: "cookbooks"`,
			[]*rule{on("test -d", no)}, ErrFolders, "vgo reload"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := toolSetup(t, map[string]string{"cookbooks/a/x": ""}, Options{}, tt.line)
			answers(f.comm, append(tt.rules, tempDirs())...)
			err := f.on("debian")
			if !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.say) {
				t.Errorf("%v, want %v with %q", err, tt.want, tt.say)
			}
			if tt.name == "not accepted" && len(runs(f, "--json-attributes")) != 1 {
				t.Error("another attempt cannot accept the license")
			}
		})
	}
}

func TestChefInstall(t *testing.T) {
	f := toolSetup(t, nil, Options{}, `config.vm.provision "chef_apply", recipe: "log 'x'", license_id: "lic-id-1", version: "18.2"`)
	answers(f.comm, tempDirs(), on("test -x '/opt/chef", no, yes), on("command -v curl", no))
	if err := f.on("rocky"); err != nil {
		t.Fatal(err)
	}
	if len(runs(f, " -y install curl")) != 1 {
		t.Errorf("curl: %q", f.comm.Events())
	}
	expectOne(t, f, "install.sh", `sudo script=$(mktemp) && curl -fsSL -o "$script" 'https://omnitruck.chef.io/install.sh' && `+
		`CHEF_LICENSE_KEY='lic-id-1' bash "$script" '-P' 'chef' '-c' 'stable' '-v' '18.2' </dev/null; status=$?; `+
		`rm -f "$script"; test $status -eq 0`)
	recipe := "/tmp/vagrant-chef-apply/recipe-" + sha1Hex("log 'x'") + ".rb"
	if got := placedFiles(f)[recipe]; got.content != "log 'x'" {
		t.Errorf("recipe: %+v", got)
	}
	expectOne(t, f, "--log_level", "sudo 'chef-apply' '"+recipe+"' --log_level 'info' </dev/null")

	f = toolSetup(t, nil, Options{}, `config.vm.provision "chef_apply", recipe: "x", product: "cinc"`)
	answers(f.comm, on("test -x", no))
	if err := f.on("alpine"); !errors.Is(err, ErrInstall) {
		t.Errorf("alpine: %v", err)
	}
}

func TestChefAttemptsAndNode(t *testing.T) {
	f := toolSetup(t, map[string]string{"v.pem": key}, Options{}, `config.vm.provision "chef_client",`,
		`  chef_server_url: "https://chef.test/organizations/o", validation_key_path: "v.pem", attempts: 3`)
	answers(f.comm, tempDirs(), on("--json-attributes", remote.Reply{Status: 1}, remote.Reply{Status: 1}, yes))
	if err := f.on("debian"); err != nil {
		t.Fatal(err)
	}
	if got := runs(f, "--json-attributes"); len(got) != 3 || len(runs(f, "wait")) != 2 {
		t.Errorf("attempts: %q", f.comm.Events())
	}
	files := placedFiles(f)
	config := files["/tmp/vagrant-chef/client.rb"].content
	name, err := f.m.Data().ReadFile(chefNodeFile)
	if err != nil || !regexp.MustCompile(`^vagrant-[0-9a-f]{8}$`).Match(name) ||
		!strings.Contains(config, "node_name '"+string(name)+"'") || strings.Contains(config, "ssl_verify_mode") ||
		!strings.Contains(config, "chef_server_url 'https://chef.test/organizations/o'") {
		t.Errorf("name %q, %v:\n%s", name, err, config)
	}
	if files["/tmp/vagrant-chef/validation.pem"].mode != "0600" {
		t.Errorf("%+v", files)
	}
	// The name stays.
	if err := f.on("debian"); err != nil {
		t.Fatal(err)
	}
	if again, _ := f.m.Data().ReadFile(chefNodeFile); string(again) != string(name) {
		t.Errorf("the name became %q", again)
	}
}

func TestPuppetApply(t *testing.T) {
	files := map[string]string{"manifests/default.pp": "", "mods/m/x": "", "hiera.yaml": "h", "envs/test/x": ""}
	f := toolSetup(t, files, Options{}, `config.vm.provision "puppet", module_path: "mods", options: "--verbose",`,
		`  hiera_config_path: "hiera.yaml", facter: { "b" => "it's", "a" => 1 }, working_directory: "/w d",`,
		`  environment_variables: { "X" => "$(y)" }`)
	answers(f.comm, tempDirs(), on("command -v 'puppet'", no), on(" apply ", remote.Reply{Status: 2}))
	if err := f.on("debian"); err != nil {
		t.Fatal(err)
	}
	c := f.m.Config().VM.Provisioners[0].Puppet
	expectOne(t, f, " apply ", `sudo cd '/w d' && X='$(y)' FACTER_a='1' FACTER_b='it'\''s' '/opt/puppetlabs/bin/puppet' apply `+
		`'--verbose' '--modulepath' '`+c.ModulePath.V[0].Guest+`:/etc/puppet/modules' `+
		`'--hiera_config=/tmp/vagrant-puppet/hiera.yaml' '--color=false' '--detailed-exitcodes' '`+
		c.ManifestsPath.V.Guest+`/default.pp' </dev/null`)

	for _, status := range []int{1, 4, 6} {
		answers(f.comm, tempDirs(), on(" apply ", remote.Reply{Status: status}))
		if err := f.on("debian"); !errors.Is(err, ErrCommand) {
			t.Errorf("status %d: %v", status, err)
		}
	}
	answers(f.comm, tempDirs(), on("command -v", no))
	if err := f.on("debian"); !errors.Is(err, ErrToolMissing) || !strings.Contains(err.Error(), "OpenVox") {
		t.Errorf("no puppet: %v", err)
	}
}

func TestPuppetEnvironment(t *testing.T) {
	for _, tt := range []struct{ conf, facts, want string }{
		{"", "/etc/puppetlabs/facter/facts.d", "/tmp/vagrant-puppet/environments/test/manifests"},
		{"modulepath = x\nmanifest = site.pp\n", "/etc/facter/facts.d", "/tmp/vagrant-puppet/environments/test/site.pp"},
		{"manifest = $codedir/$environment/x.pp\n", "/etc/facter/facts.d", "/tmp/vagrant-puppet/test/x.pp"},
	} {
		f := toolSetup(t, map[string]string{"envs/test/x": ""}, Options{}, `config.vm.provision "puppet",`,
			`  environment_path: "envs", environment: "test", structured_facts: true, facter: { "a" => [1] }`)
		own := yes
		if tt.facts == debianFacts {
			own = no
		}
		answers(f.comm, tempDirs(), on("environment.conf", says(tt.conf)), on("test -d /opt/puppetlabs", own))
		if err := f.on("debian"); err != nil {
			t.Fatal(err)
		}
		expectOne(t, f, " apply ", `sudo 'puppet' apply '--color=false' '--detailed-exitcodes' '--environmentpath' `+
			`'/tmp/vagrant-puppet/environments' '--environment' 'test' '`+tt.want+`' </dev/null`)
		if got := placedFiles(f)[tt.facts+"/vagrant_facts.yaml"]; got.content != `{"a":[1]}`+"\n" {
			t.Errorf("facts: %+v", got)
		}
	}
}

func TestPuppetServer(t *testing.T) {
	f := toolSetup(t, map[string]string{"c.pem": "cert", "k.pem": key}, Options{},
		`config.vm.provision "puppet_server", puppet_server: "p.test", puppet_node: "n.test",`,
		`  client_cert_path: "c.pem", client_private_key_path: "k.pem", options: "-t"`)
	answers(f.comm, tempDirs(), on("'agent'", no))
	if err := f.on("debian"); !errors.Is(err, ErrCommand) {
		t.Fatal(err)
	}
	expectOne(t, f, "'agent'", `sudo 'puppet' 'agent' '--onetime' '--no-daemonize' '-t' '--certname' 'n.test' `+
		`'--certdir=/tmp/T/certs' '--privatekeydir=/tmp/T/private_keys' '--color=false' '--server' 'p.test' `+
		`'--detailed-exitcodes' </dev/null`)
	files := placedFiles(f)
	if files["/tmp/T/private_keys/n.test.pem"] != (placedFile{"0600", key}) || files["/tmp/T/certs/n.test.pem"].content != "cert" {
		t.Errorf("files: %+v", files)
	}
	// Also after a failure.
	if e := f.comm.Events(); e[len(e)-1] != "sudo rm -rf -- '/tmp/T'" {
		t.Errorf("the key stays: %q", e)
	}
	if strings.Contains(f.h.Scrubber.Scrub(keySecret), keySecret) {
		t.Error("the key is not masked")
	}
}

// saltFetcher serves the bootstrap script and its checksum.
type saltFetcher struct{ sum string }

func (f saltFetcher) Get(_ context.Context, r download.Request, _ int64) ([]byte, http.Header, string, error) {
	if strings.HasSuffix(r.URL, ".sha256") {
		return []byte(f.sum + "  bootstrap-salt.sh\n"), nil, r.URL, nil
	}
	return []byte("the script"), nil, r.URL, nil
}

func goodSalt() Options {
	sum := sha256.Sum256([]byte("the script"))
	return Options{Fetcher: saltFetcher{hex.EncodeToString(sum[:])}}
}

func TestSaltMinion(t *testing.T) {
	files := map[string]string{"salt/minion": "file_client: local\n", "salt/key/minion.key": key, "salt/key/minion.pub": "pub"}
	f := toolSetup(t, files, goodSalt(), `config.vm.provision "salt" do |s|`,
		`  s.masterless = true`, `  s.run_highstate = true`, `  s.minion_id = "m"`, `  s.master_id = "10.0.0.1"`,
		`  s.run_service = false`, `  s.install_type = "stable"`, `  s.version = "3007"`, `  s.pillar({ "a" => "it's" })`, `end`)
	answers(f.comm, tempDirs(), on("command -v salt-minion", no, yes), on("state.highstate", says("states\n")))
	if err := f.on("debian"); err != nil {
		t.Fatal(err)
	}
	expectOne(t, f, "bootstrap_salt.sh' '", `sudo '/tmp/T/bootstrap_salt.sh' '-F' '-c' '/tmp/T' '-X' '-i' 'm' '-A' '10.0.0.1' `+
		`'stable' '3007' </dev/null`)
	expectOne(t, f, "state.highstate", `sudo 'salt-call' 'state.highstate' '--retcode-passthrough' '--local' '--id' 'm' `+
		`'--log-level=debug' '--no-color' 'pillar={"a":"it'\''s"}' </dev/null`)
	placed := placedFiles(f)
	if placed["/tmp/T/minion.pem"] != (placedFile{"0600", key}) || placed["/tmp/T/minion"].content != "file_client: local\n" ||
		placed["/tmp/T/bootstrap_salt.sh"] != (placedFile{"0700", "the script"}) {
		t.Errorf("files: %+v", placed)
	}
	if strings.Contains(f.said.Text("detail"), "states") {
		t.Error("shown without verbose")
	}

	// It is there: only configured, and the names are written by vgo.
	mark := len(f.comm.Events())
	answers(f.comm, tempDirs(), on("state.highstate", remote.Reply{Status: 2, Stdout: "a state failed\n"}))
	if err := f.on("debian"); !errors.Is(err, ErrCommand) {
		t.Errorf("a failed state: %v", err)
	}
	if !strings.Contains(f.said.Text("detail"), "a state failed") {
		t.Error("the output of a failure is not shown")
	}
	later := strings.Join(f.comm.Events()[mark:], "\n")
	for _, want := range []string{`'-F' '-c' '/tmp/T' '-C' '-X' 'stable'`, "'/etc/salt/minion_id'", "'/etc/salt/minion.d/99-master-address.conf'"} {
		if !strings.Contains(later, want) {
			t.Errorf("no %s in:\n%s", want, later)
		}
	}
}

func TestSaltMaster(t *testing.T) {
	f := toolSetup(t, map[string]string{"m.pub": "pub"}, goodSalt(), `config.vm.provision "salt", install_master: true,`,
		`  seed_master: { "web" => "m.pub" }, run_highstate: true, orchestrations: ["o.x"], verbose: true, colorize: true`)
	answers(f.comm, tempDirs())
	if err := f.on("debian"); err != nil {
		t.Fatal(err)
	}
	expectOne(t, f, "bootstrap_salt.sh' '", `sudo '/tmp/T/bootstrap_salt.sh' '-F' '-c' '/tmp/T' '-k' '/tmp/T/minion-seed-keys' '-C' '-M' </dev/null`)
	expectOne(t, f, "state.highstate", `sudo 'salt' '*' 'state.highstate' '--verbose' '--log-level=debug' '--force-color' </dev/null`)
	expectOne(t, f, "salt-run", `sudo salt-run -l info state.orchestrate 'o.x' </dev/null`)
	if placedFiles(f)["/tmp/T/minion-seed-keys/web"].content != "pub" {
		t.Errorf("files: %+v", placedFiles(f))
	}
}

// The salt command ends with status 0 when it reaches nobody.
func TestSaltMasterSilent(t *testing.T) {
	gone := on("saltutil.sync_all", says("The salt master could not be contacted. Is master running?\n"))
	for _, tt := range []struct {
		line, say string
		rules     []*rule
	}{
		{`run_highstate: true`, "no minion answers", []*rule{on("test.ping", no)}},
		{`run_highstate: true`, "master is not running", []*rule{gone}},
		{`orchestrations: ["o"]`, "master is not running", []*rule{gone}},
	} {
		f := toolSetup(t, map[string]string{"m.pub": "pub"}, goodSalt(),
			`config.vm.provision "salt", install_master: true, seed_master: { "web" => "m.pub" }, `+tt.line)
		answers(f.comm, append(tt.rules, tempDirs())...)
		if err := f.on("debian"); !errors.Is(err, ErrSalt) || !strings.Contains(err.Error(), tt.say) {
			t.Errorf("%s: %v, want %q", tt.line, err, tt.say)
		}
	}
}

func TestSaltScriptChecksum(t *testing.T) {
	f := toolSetup(t, nil, Options{Fetcher: saltFetcher{strings.Repeat("0", 64)}}, `config.vm.provision "salt"`)
	answers(f.comm, tempDirs(), on("command -v salt-minion", no))
	if err := f.on("debian"); !errors.Is(err, ErrScript) || len(f.comm.Uploads()) != 0 {
		t.Errorf("a wrong checksum: %v", err)
	}
	if e := f.comm.Events(); e[len(e)-1] != "sudo rm -rf -- '/tmp/T'" {
		t.Errorf("events: %q", e)
	}
}

func TestCFEngineInstall(t *testing.T) {
	line := `config.vm.provision "cfengine", mode: "single_run"`
	for _, tt := range []struct{ guest, file, content, command string }{
		{"debian", "/etc/apt/sources.list.d/cfengine-community.list", "apt/packages stable main\n",
			apt + "install -y -qq 'cfengine-community'"},
		{"kali", "/etc/apt/sources.list.d/cfengine-community.list", "apt/packages stable main\n",
			apt + "install -y -qq 'cfengine-community'"},
		{"rocky", "/etc/yum.repos.d/cfengine-community.repo", "gpgcheck=1\n", " -y install 'cfengine-community'"},
		{"suse", "", "", "zypper -n install 'cfengine-community'"},
	} {
		f := toolSetup(t, nil, Options{}, line)
		answers(f.comm, tempDirs(), on("test -x "+cfengineAgent, no, yes))
		if err := f.on(tt.guest); err != nil {
			t.Fatalf("%s: %v", tt.guest, err)
		}
		if len(runs(f, tt.command)) != 1 {
			t.Errorf("%s: %q", tt.guest, f.comm.Events())
		}
		if tt.file != "" && !strings.Contains(placedFiles(f)[tt.file].content, tt.content) {
			t.Errorf("%s: %+v", tt.guest, placedFiles(f))
		}
	}
	f := toolSetup(t, nil, Options{}, line)
	answers(f.comm, on("test -x", no))
	if err := f.on("alpine"); !errors.Is(err, ErrInstall) {
		t.Errorf("alpine: %v", err)
	}
	f = toolSetup(t, nil, Options{}, line+`, install: false`)
	answers(f.comm, on("test -x", no))
	if err := f.on("debian"); !errors.Is(err, ErrToolMissing) {
		t.Errorf("install = false: %v", err)
	}
}

func TestCFEngineBootstrap(t *testing.T) {
	f := toolSetup(t, map[string]string{"t.cf": "policy", "files/x": ""}, Options{}, `config.vm.provision "cfengine",`,
		`  am_policy_hub: true, classes: ["c1"], run_file: "t.cf", files_path: "files", extra_agent_args: "-v"`)
	answers(f.comm, tempDirs(), on("policy_server.dat", no), on("hostname -I", says("10.1.2.3 172.17.0.1 \n")))
	if err := f.on("debian"); err != nil {
		t.Fatal(err)
	}
	agent := "sudo " + cfengineAgent
	want := []string{
		agent + " '--bootstrap' '10.1.2.3' </dev/null",
		agent + " '-KI' '-f' '/var/cfengine/masterfiles/failsafe.cf' '-Dc1' </dev/null",
		agent + " '-KI' '-Dc1' '-v' </dev/null",
		agent + " '-KI' '-f' '/tmp/vagrant-cfengine-file' '-Dc1' '-v' </dev/null",
	}
	got := slices.DeleteFunc(runs(f, cfengineAgent), func(s string) bool { return strings.Contains(s, "test -x") })
	expectEvents(t, got, want)
	if len(runs(f, "cf-promises -f '/tmp/vagrant-cfengine-file'")) != 1 {
		t.Error("the file is not checked")
	}
	if len(runs(f, "cp -R -- '/tmp/T/files/.' /var/cfengine")) != 1 {
		t.Errorf("files_path: %q", f.comm.Events())
	}

	// A machine that has a policy server keeps it.
	answers(f.comm, tempDirs())
	mark := len(f.comm.Events())
	if err := f.on("debian"); err != nil {
		t.Fatal(err)
	}
	if later := strings.Join(f.comm.Events()[mark:], "\n"); strings.Contains(later, "--bootstrap") {
		t.Errorf("again:\n%s", later)
	}
}

// A machine reached with winrm is refused before anything is made.
func TestToolsOnWindows(t *testing.T) {
	for _, line := range []string{
		`"chef_solo"`, `"chef_apply", recipe: "x"`, `"puppet_server"`, `"salt"`, `"cfengine", am_policy_hub: true`,
	} {
		f := setup(t, Options{}, `config.vm.communicator = "winrm"`, `config.vm.provision `+line)
		if err := f.run.Check(t.Context(), f.m, core.ProvisionRequest{}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: %v", line, err)
		}
	}
}

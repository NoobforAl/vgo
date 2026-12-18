package load

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/platform"
)

// Both file formats say the same of a Windows machine.
func TestWinRMInBothFormats(t *testing.T) {
	for name, content := range map[string]string{
		"Vagrantfile": `Vagrant.configure("2") do |config|
  config.vm.box = "w"
  config.vm.communicator = "winrm"
  config.vm.guest = :windows
  config.winrm.username = "admin"
  config.winrm.password = "long secret"
  config.winrm.transport = :ssl
  config.winrm.timeout = 60
  config.winrm.ssl_peer_verification = false
  config.winrm.execution_time_limit = "PT30M"
  config.rdp.search_port = 3390
end
`,
		"Vagrantfile.hcl": `vm {
  box          = "w"
  communicator = "winrm"
  guest        = "windows"
}
winrm {
  username              = "admin"
  password              = "long secret"
  transport             = "ssl"
  timeout               = 60
  ssl_peer_verification = false
  execution_time_limit  = "PT30M"
}
rdp {
  search_port = 3390
}
`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		env := map[string]string{"VGO_HOME": filepath.Join(dir, "home")}
		host := platform.Host()
		host.LookupEnv = func(k string) (string, bool) { v, ok := env[k]; return v, ok }
		host.Getwd = func() (string, error) { return dir, nil }
		loaded, err := Load(host, config.PluginTypes{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		cfg := loaded.Env.Machines[0].Config
		w := cfg.WinRM
		if !cfg.UsesWinRM() || w.Username.V != "admin" || w.Password.V != "long secret" || w.Transport.V != "ssl" ||
			w.Timeout.V != 60 || w.SSLPeerVerification.V || w.ExecutionTimeLimit.V != "PT30M" ||
			w.GuestPort.V != 5986 || cfg.RDP.SearchPort.V != 3390 {
			t.Errorf("%s: %+v, %+v", name, w, cfg.RDP)
		}
		if len(loaded.Sensitive) != 1 || loaded.Sensitive[0] != "long secret" {
			t.Errorf("%s: the password is not masked", name)
		}
		if diags := loaded.Env.Validate(); diags.HasErrors() {
			t.Errorf("%s: %v", name, diags)
		}
	}
}

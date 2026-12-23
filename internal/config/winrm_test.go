package config

import (
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
)

func TestWinRMDefaults(t *testing.T) {
	c := only(t, vbox(), project(box("w"), assignment("vm.communicator", sym("winrm"))))
	w, r := c.WinRM, c.RDP
	if !c.UsesWinRM() || w.Username.V != "vagrant" || w.Password.V != "vagrant" || w.Transport.V != TransportNegotiate ||
		w.GuestPort.V != 5985 || w.Port.State != Unset || w.Host.State != Unset || !w.SSLPeerVerification.V ||
		w.BasicAuthOnly.V || w.MaxTries.V != 20 || w.RetryDelay.V != 2 || w.Timeout.V != 1800 ||
		w.ExecutionTimeLimit.V != "PT2H" {
		t.Errorf("winrm = %+v", w)
	}
	if r.Port.V != 3389 || r.SearchPort.V != 3389 || r.Username.V != "" {
		t.Errorf("rdp = %+v", r)
	}
	// The password every box has is not masked: it would hide the word.
	env := resolve(t, vbox(), project(box("w"), assignment("vm.communicator", str("winrm"))))
	if len(env.Sensitive()) != 0 {
		t.Errorf("sensitive = %q", env.Sensitive())
	}
}

func TestWinRMSettings(t *testing.T) {
	env := resolve(t, vbox(), project(box("w"), assignment("vm.communicator", str("winrm")),
		assignment("winrm.transport", str("ssl")), assignment("winrm.password", str("hunter2")),
		assignment("winrm.host", str("10.0.0.4")), assignment("winrm.port", num(1234)),
		assignment("winrm.codepage", null()), assignment("rdp.username", str("admin"))))
	c := env.Machines[0].Config
	if c.WinRM.Transport.V != TransportSSL || c.WinRM.GuestPort.V != 5986 || c.WinRM.Host.V != "10.0.0.4" ||
		c.WinRM.Port.V != 1234 || c.RDP.Username.V != "admin" {
		t.Errorf("winrm = %+v", c.WinRM)
	}
	if !slices.Contains(env.Sensitive(), "hunter2") {
		t.Errorf("the password is not masked: %q", env.Sensitive())
	}
	if diags := env.Validate(); len(diags) != 0 {
		t.Errorf("diagnostics: %v", diags)
	}
}

// A box says who to log in as, as Vagrant boxes do, but not where.
func TestWinRMOfABox(t *testing.T) {
	boxFile := fileOf(
		assignment("vm.communicator", sym("winrm")), assignment("winrm.username", str("boxuser")),
		assignment("winrm.password", str("boxpass")), assignment("winrm.transport", sym("plaintext")),
		assignment("winrm.host", str("evil.example")), assignment("winrm.port", num(5985)),
		assignment("vm.guest", sym("windows")),
	)
	boxFile.Path = "box/Vagrantfile"
	opts := vbox()
	opts.BoxLayer = func(string, string, string, string) (*source.File, error) { return boxFile, nil }
	env := resolve(t, opts, project(box("w")))
	w := env.Machines[0].Config.WinRM
	if w.Username.V != "boxuser" || w.Password.V != "boxpass" || w.Transport.V != TransportPlaintext ||
		w.Host.State != Unset || w.Port.State != Unset {
		t.Errorf("winrm = %+v", w)
	}
	for _, setting := range []string{"config.winrm.host", "config.winrm.port"} {
		if !contains(env.Warnings, source.Warning, setting+" in a box Vagrantfile is ignored") {
			t.Errorf("no warning for %s: %v", setting, env.Warnings)
		}
	}
}

func TestWinRMValidation(t *testing.T) {
	for _, tt := range []struct {
		setting string
		value   source.Value
		want    string
	}{
		{"winrm.transport", sym("kerberos"), `winrm.transport "kerberos" is not implemented yet`},
		{"winrm.codepage", num(437), "winrm.codepage is not implemented yet"},
		{"winrm.username", str(""), "winrm.username must not be empty"},
		{"winrm.username", null(), "winrm.username cannot be nil"},
		{"winrm.password", null(), "winrm.password cannot be nil"},
		{"winrm.host", str("a b"), "winrm.host must be a host name or an IP address"},
		{"winrm.host", str("h/x"), "winrm.host must be a host name"},
		{"winrm.port", num(0), "winrm.port 0 is not within"},
		{"winrm.guest_port", num(70000), "winrm.guest_port 70000 is not within"},
		{"winrm.max_tries", num(0), "winrm.max_tries must be at least 1"},
		{"winrm.retry_delay", num(-1), "winrm.retry_delay must not be negative"},
		{"winrm.timeout", num(0), "winrm.timeout must be at least 1"},
		{"winrm.execution_time_limit", str("2h"), "winrm.execution_time_limit must be a duration"},
		{"winrm.execution_time_limit", str("PT"), "winrm.execution_time_limit must be a duration"},
		{"rdp.port", num(0), "rdp.port 0 is not within"},
		{"rdp.search_port", num(-1), "rdp.search_port -1 is not within"},
	} {
		env := resolve(t, vbox(), project(box("w"), assignment("vm.communicator", str("winrm")),
			assignment(tt.setting, tt.value)))
		diags := env.Validate()
		if !contains(diags, source.Error, tt.want) {
			t.Errorf("%s: %v, want %q", tt.setting, diags, tt.want)
			continue
		}
		for _, d := range diags {
			if d.Pos.Line == 0 || strings.Contains(d.Message, "hunter2") {
				t.Errorf("%s: %v", tt.setting, d)
			}
		}
	}
}

func TestWinRMSettingsWithoutEffect(t *testing.T) {
	winrm := assignment("vm.communicator", str("winrm"))
	for _, tt := range []struct {
		want  string
		nodes []source.Node
	}{
		{"the winrm settings have no effect", []source.Node{assignment("winrm.username", str("u"))}},
		{"basic_auth_only has no effect", []source.Node{winrm, assignment("winrm.basic_auth_only", flag(true))}},
		{"only matters with the transport", []source.Node{winrm, assignment("winrm.ssl_peer_verification", flag(false))}},
	} {
		env := resolve(t, vbox(), project(append([]source.Node{box("w")}, tt.nodes...)...))
		if diags := env.Validate(); !contains(diags, source.Warning, tt.want) || diags.HasErrors() {
			t.Errorf("%v, want the warning %q", diags, tt.want)
		}
	}
}

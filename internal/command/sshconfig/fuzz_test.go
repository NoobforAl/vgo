package sshconfig

import (
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
)

// The values in the output come from the project file and the provider. They
// must not add a line or a Host section of their own.
func FuzzRender(f *testing.F) {
	f.Add("default", "127.0.0.1", "vagrant", `C:\Users\me\key`, "", "")
	f.Add("web", "h\nHost evil", "u", "/k 100%", "ssh -W %h:%p jump", "/etc/ssh/extra conf")
	f.Add("a b", "h", "u\x00", "k", "p\r", "i")
	f.Fuzz(func(t *testing.T, host, hostname, user, key, proxy, include string) {
		var s config.SSH
		s.Config.V = include
		s.ProxyCommand.V = proxy
		info := &core.SSHInfo{Host: hostname, Port: 22, Username: user, PrivateKeyPaths: []string{key}}
		for _, goos := range []string{"windows", "linux"} {
			text, err := render(goos, host, info, &s)
			if err != nil {
				continue
			}
			lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
			if lines[0] != "Host "+host {
				t.Fatalf("first line %q, want the host %q", lines[0], host)
			}
			for _, l := range lines[1:] {
				if !strings.HasPrefix(l, "  ") || strings.ContainsAny(l, "\r\x00") {
					t.Fatalf("%q holds the line %q, which is not an option", text, l)
				}
			}
		}
	})
}

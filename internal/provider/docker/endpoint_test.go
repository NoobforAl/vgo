package docker

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/NoobforAl/vgo/internal/platform"
)

// dockerHome writes a configuration directory of the docker program and returns
// the platform of a user with these variables.
func dockerHome(t *testing.T, current string, env map[string]string, contexts map[string]string, tls ...string) platform.Platform {
	t.Helper()
	home := t.TempDir()
	put := func(path, content string) {
		full := filepath.Join(home, ".docker", filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	id := func(name string) string {
		sum := sha256.Sum256([]byte(name))
		return hex.EncodeToString(sum[:])
	}
	if current != "" {
		put("config.json", `{"currentContext":"`+current+`","credsStore":"desktop"}`)
	}
	for name, meta := range contexts {
		put("contexts/meta/"+id(name)+"/meta.json", meta)
	}
	for _, name := range tls {
		put("contexts/tls/"+id(name)+"/docker/ca.pem", "ca")
	}
	return platform.Platform{
		LookupEnv:   func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		UserHomeDir: func() (string, error) { return home, nil },
	}
}

func meta(host string) string {
	return `{"Name":"x","Endpoints":{"docker":{"Host":"` + host + `","SkipTLSVerify":false}}}`
}

func TestResolveEndpoint(t *testing.T) {
	contexts := map[string]string{
		"desktop-linux": meta("npipe:////./pipe/dockerDesktopLinuxEngine"),
		"remote":        meta("tcp://build.example:2376"),
		"over-ssh":      meta("ssh://me@build.example"),
		"insecure":      `{"Endpoints":{"docker":{"Host":"tcp://a:2376","SkipTLSVerify":true}}}`,
	}
	for _, tc := range []struct {
		name    string
		current string
		env     map[string]string
		host    string
		tls     bool
		fails   bool
	}{
		{name: "nothing", host: ""},
		{name: "default context", current: "default", host: ""},
		{name: "current context", current: "desktop-linux", host: "npipe:////./pipe/dockerDesktopLinuxEngine"},
		{name: "DOCKER_CONTEXT", current: "desktop-linux", env: map[string]string{"DOCKER_CONTEXT": "remote"},
			host: "tcp://build.example:2376", tls: true},
		{name: "DOCKER_HOST wins", current: "desktop-linux", env: map[string]string{
			"DOCKER_HOST": "tcp://10.0.0.1:2375", "DOCKER_CONTEXT": "remote",
		}, host: "tcp://10.0.0.1:2375"},
		{name: "DOCKER_TLS_VERIFY", env: map[string]string{"DOCKER_HOST": "tcp://a:2376", "DOCKER_TLS_VERIFY": "1"},
			host: "tcp://a:2376", tls: true},
		{name: "ssh", current: "over-ssh", fails: true},
		{name: "ssh in DOCKER_HOST", env: map[string]string{"DOCKER_HOST": "ssh://a"}, fails: true},
		{name: "unchecked certificate", current: "insecure", fails: true},
		{name: "unknown context", current: "gone", fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveEndpoint(dockerHome(t, tc.current, tc.env, contexts, "remote"))
			switch {
			case tc.fails:
				if !errors.Is(err, ErrEndpoint) {
					t.Errorf("got %+v, %v; want ErrEndpoint", got, err)
				}
			case err != nil:
				t.Error(err)
			case got.host != tc.host || got.tls != tc.tls:
				t.Errorf("host %q, tls %v", got.host, got.tls)
			case tc.name == "DOCKER_CONTEXT" && (filepath.Base(got.ca) != "ca.pem" || got.cert != ""):
				t.Errorf("certificates: %+v", got)
			}
		})
	}
}

func TestRemoteHost(t *testing.T) {
	for host, want := range map[string]string{
		"": "", "npipe:////./pipe/x": "", "unix:///var/run/docker.sock": "", "tcp://127.0.0.1:2375": "",
		"tcp://localhost:2375": "", "tcp://[::1]:2375": "", "tcp://10.1.2.3:2375": "10.1.2.3",
	} {
		if got := (endpoint{host: host}).remoteHost(); got != want {
			t.Errorf("%q: %q, want %q", host, got, want)
		}
	}
}

func TestIgnored(t *testing.T) {
	dir := t.TempDir()
	rules := "\uFEFF# note\n/top\n*.tmp\nlogs\n!logs/keep.txt\ndeep/**/x\n**/*.bak\nbuild/**\n"
	if err := os.WriteFile(filepath.Join(dir, ".dockerignore"), []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ignoreRules(dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"top": true, "top/inside": true, "sub/top": false,
		"a.tmp": true, "sub/a.tmp": false,
		"logs": true, "logs/a": true, "logs/keep.txt": false,
		"deep/x": true, "deep/a/b/x": true, "deep/y": false,
		"a.bak": true, "a/b/c.bak": true,
		"build": false, "build/out": true,
		"Dockerfile": false,
	} {
		if ignored(got, name) != want {
			t.Errorf("%q: ignored = %v", name, !want)
		}
	}
}

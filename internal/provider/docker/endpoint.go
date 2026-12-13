// SPDX-License-Identifier: MIT

package docker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"

	"github.com/moby/moby/client"

	"github.com/NoobforAl/vgo/internal/platform"
)

// endpoint is where the Docker engine listens, chosen as the docker program
// chooses it.
type endpoint struct {
	host string // empty is the usual socket or pipe of this system

	tls           bool
	ca, cert, key string // files; each may be empty
}

// resolveEndpoint follows DOCKER_HOST, then DOCKER_CONTEXT, then the current
// context of the docker configuration.
func resolveEndpoint(p platform.Platform) (endpoint, error) {
	if host := p.Getenv("DOCKER_HOST"); host != "" {
		e := endpoint{host: host}
		if p.Getenv("DOCKER_TLS_VERIFY") != "" {
			dir := p.Getenv("DOCKER_CERT_PATH")
			if dir == "" {
				config, err := configDir(p)
				if err != nil {
					return endpoint{}, err
				}
				dir = config
			}
			e.useTLS(dir)
		}
		return e.checked()
	}
	config, err := configDir(p)
	if err != nil {
		return endpoint{}, err
	}
	name := p.Getenv("DOCKER_CONTEXT")
	if name == "" {
		var file struct {
			CurrentContext string `json:"currentContext"`
		}
		if err := readJSON(filepath.Join(config, "config.json"), &file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return endpoint{}, ErrEndpoint.With("reason", err.Error())
		}
		name = file.CurrentContext
	}
	if name == "" || name == "default" {
		return endpoint{}, nil
	}
	return contextEndpoint(config, name)
}

// contextEndpoint reads a context that "docker context" stored.
func contextEndpoint(config, name string) (endpoint, error) {
	sum := sha256.Sum256([]byte(name))
	id := hex.EncodeToString(sum[:])
	var meta struct {
		Endpoints map[string]struct {
			Host          string
			SkipTLSVerify bool
		}
	}
	if err := readJSON(filepath.Join(config, "contexts", "meta", id, "meta.json"), &meta); err != nil {
		return endpoint{}, ErrEndpoint.With("reason", fmt.Sprintf("the Docker context %q cannot be read: %v", name, err))
	}
	found, ok := meta.Endpoints["docker"]
	if !ok || found.Host == "" {
		return endpoint{}, ErrEndpoint.With("reason", fmt.Sprintf("the Docker context %q names no engine", name))
	}
	if found.SkipTLSVerify {
		return endpoint{}, ErrEndpoint.With("reason", fmt.Sprintf(
			"the Docker context %q does not check the server certificate, which vgo does not support", name))
	}
	e := endpoint{host: found.Host}
	dir := filepath.Join(config, "contexts", "tls", id, "docker")
	if _, err := os.Stat(dir); err == nil {
		e.useTLS(dir)
	}
	return e.checked()
}

func (e *endpoint) useTLS(dir string) {
	e.tls = true
	for name, to := range map[string]*string{"ca.pem": &e.ca, "cert.pem": &e.cert, "key.pem": &e.key} {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err == nil {
			*to = path
		}
	}
}

func (e endpoint) checked() (endpoint, error) {
	u, err := url.Parse(e.host)
	if err != nil {
		return endpoint{}, ErrEndpoint.With("reason", "the address is not a URL")
	}
	if u.Scheme == "ssh" {
		return endpoint{}, ErrEndpoint.With("reason", "ssh:// addresses are not supported; "+
			"use a tcp://, unix:// or npipe:// address, or another Docker context")
	}
	return e, nil
}

// remoteHost returns the name of the computer the engine runs on, when it is
// reached over the network and is not this one.
func (e endpoint) remoteHost() string {
	u, err := url.Parse(e.host)
	if err != nil || (u.Scheme != "tcp" && u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	name := u.Hostname()
	if ip := net.ParseIP(name); name == "localhost" || (ip != nil && ip.IsLoopback()) {
		return ""
	}
	return name
}

func (e endpoint) client() (*client.Client, error) {
	opts := []client.Opt{client.WithAPIVersionFromEnv()}
	if e.host != "" {
		opts = append(opts, client.WithHost(e.host))
	}
	if e.tls {
		opts = append(opts, client.WithTLSClientConfig(e.ca, e.cert, e.key))
	}
	c, err := client.New(opts...)
	if err != nil {
		return nil, ErrEndpoint.With("reason", err.Error())
	}
	return c, nil
}

// configDir is where the docker program keeps its configuration.
func configDir(p platform.Platform) (string, error) {
	if dir := p.Getenv("DOCKER_CONFIG"); dir != "" {
		return dir, nil
	}
	home, err := p.UserHomeDir()
	if err != nil {
		return "", ErrEndpoint.With("reason", "the home directory was not found").Wrap(err)
	}
	return filepath.Join(home, ".docker"), nil
}

func readJSON(path string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

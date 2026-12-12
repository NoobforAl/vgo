// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// SSHConnect holds how to reach a machine over SSH.
type SSHConnect struct {
	Host                        Value[string]
	Port                        Value[int]
	Config                      Value[string]
	ConnectRetries              Value[int]
	ConnectRetryDelay           Value[float64] // seconds
	ConnectTimeout              Value[int]     // seconds
	PrivateKeyPath              Value[[]string]
	Username                    Value[string]
	Password                    Value[string]
	InsertKey                   Value[bool]
	KeysOnly                    Value[bool]
	KeyType                     Value[string]
	Paranoid                    Value[string] // deprecated; empty when false
	VerifyHostKey               Value[string]
	Compression                 Value[bool]
	DSAAuthentication           Value[bool]
	ExtraArgs                   Value[[]string]
	RemoteUser                  Value[string]
	DisableDeprecatedAlgorithms Value[bool]
}

// SSH holds the "ssh" settings. Default fills what the provider and the other
// settings leave open.
type SSH struct {
	SSHConnect
	ForwardAgent          Value[bool]
	ForwardX11            Value[bool]
	ForwardEnv            Value[[]string] // names; empty when false
	GuestPort             Value[int]
	KeepAlive             Value[bool]
	Shell                 Value[string]
	ProxyCommand          Value[string]
	SSHCommand            Value[string]
	PTY                   Value[bool]
	SudoCommand           Value[string]
	ExportCommandTemplate Value[string]
	Default               SSHConnect
}

var hostKeyModes = map[string]string{
	"never": "never", "accept_new": "accept_new", "accepts_new_or_local_tunnel": "accepts_new_or_local_tunnel",
	"always": "always", "very": "accept_new", "secure": "always",
}

// readHostKey maps old and new spellings to the net-ssh 5 names.
func readHostKey(v source.Value) (string, error) {
	if v.Kind == source.Bool {
		if v.Bool {
			return "accepts_new_or_local_tunnel", nil
		}
		return "never", nil
	}
	s, err := readName(v)
	if err != nil {
		return "", wrongKind("true, false, :never, :accept_new, :accepts_new_or_local_tunnel or :always", v)
	}
	mode, ok := hostKeyModes[s]
	if !ok {
		return "", wrongKind("true, false, :never, :accept_new, :accepts_new_or_local_tunnel or :always", v)
	}
	return mode, nil
}

func readParanoid(v source.Value) (string, error) {
	if v.Kind == source.Bool && !v.Bool {
		return "", nil
	}
	return readHostKey(v)
}

func readForwardEnv(v source.Value) ([]string, error) {
	if v.Kind == source.Bool && !v.Bool {
		return nil, nil
	}
	if v.Kind != source.List {
		return nil, wrongKind("false or a list of variable names", v)
	}
	return readStrings(v)
}

var connectFields = fields[SSHConnect]{
	key("host", func(s *SSHConnect) *Value[string] { return &s.Host }, readString),
	key("port", func(s *SSHConnect) *Value[int] { return &s.Port }, readInt),
	key("config", func(s *SSHConnect) *Value[string] { return &s.Config }, readString),
	key("connect_retries", func(s *SSHConnect) *Value[int] { return &s.ConnectRetries }, readStrictInt),
	key("connect_retry_delay", func(s *SSHConnect) *Value[float64] { return &s.ConnectRetryDelay }, readNumber),
	key("connect_timeout", func(s *SSHConnect) *Value[int] { return &s.ConnectTimeout }, readInt),
	key("private_key_path", func(s *SSHConnect) *Value[[]string] { return &s.PrivateKeyPath }, readStrings),
	key("username", func(s *SSHConnect) *Value[string] { return &s.Username }, readString),
	key("password", func(s *SSHConnect) *Value[string] { return &s.Password }, readString),
	key("insert_key", func(s *SSHConnect) *Value[bool] { return &s.InsertKey }, readBool),
	key("keys_only", func(s *SSHConnect) *Value[bool] { return &s.KeysOnly }, readBool),
	key("key_type", func(s *SSHConnect) *Value[string] { return &s.KeyType }, readName),
	key("paranoid", func(s *SSHConnect) *Value[string] { return &s.Paranoid }, readParanoid),
	key("verify_host_key", func(s *SSHConnect) *Value[string] { return &s.VerifyHostKey }, readHostKey),
	key("compression", func(s *SSHConnect) *Value[bool] { return &s.Compression }, readBool),
	key("dsa_authentication", func(s *SSHConnect) *Value[bool] { return &s.DSAAuthentication }, readBool),
	key("extra_args", func(s *SSHConnect) *Value[[]string] { return &s.ExtraArgs }, readStrings),
	key("remote_user", func(s *SSHConnect) *Value[string] { return &s.RemoteUser }, readString),
	key("disable_deprecated_algorithms", func(s *SSHConnect) *Value[bool] { return &s.DisableDeprecatedAlgorithms }, readBool),
}

var sshFields = append(lift(connectFields, func(s *SSH) *SSHConnect { return &s.SSHConnect }),
	key("forward_agent", func(s *SSH) *Value[bool] { return &s.ForwardAgent }, readBool),
	key("forward_x11", func(s *SSH) *Value[bool] { return &s.ForwardX11 }, readBool),
	key("forward_env", func(s *SSH) *Value[[]string] { return &s.ForwardEnv }, readForwardEnv),
	key("guest_port", func(s *SSH) *Value[int] { return &s.GuestPort }, readInt),
	key("keep_alive", func(s *SSH) *Value[bool] { return &s.KeepAlive }, readBool),
	key("shell", func(s *SSH) *Value[string] { return &s.Shell }, readString),
	key("proxy_command", func(s *SSH) *Value[string] { return &s.ProxyCommand }, readString),
	key("ssh_command", func(s *SSH) *Value[string] { return &s.SSHCommand }, readString),
	key("pty", func(s *SSH) *Value[bool] { return &s.PTY }, readBool),
	key("sudo_command", func(s *SSH) *Value[string] { return &s.SudoCommand }, readString),
	key("export_command_template", func(s *SSH) *Value[string] { return &s.ExportCommandTemplate }, readString),
)

func (s *SSH) merge(src *SSH) {
	sshFields.merge(s, src)
	connectFields.merge(&s.Default, &src.Default)
}

func (s *SSHConnect) finalize() {
	boolDefault(&s.InsertKey, true)
	boolDefault(&s.KeysOnly, true)
	boolDefault(&s.Compression, true)
	boolDefault(&s.DSAAuthentication, true)
	boolDefault(&s.DisableDeprecatedAlgorithms, false)
	fallback(&s.KeyType, "auto")
	fallback(&s.VerifyHostKey, "never")
	fallback(&s.ConnectTimeout, 15)
	fallback(&s.ConnectRetries, 5)
	fallback(&s.ConnectRetryDelay, 2)
	if s.Paranoid.V != "" {
		s.VerifyHostKey = set(s.Paranoid.V, s.Paranoid.Pos)
	}
	if s.RemoteUser.State == Unset {
		s.RemoteUser = s.Username
	}
}

func (s *SSH) finalize() {
	s.SSHConnect.finalize()
	boolDefault(&s.ForwardAgent, false)
	boolDefault(&s.ForwardX11, false)
	boolDefault(&s.KeepAlive, true)
	boolDefault(&s.PTY, false)
	fallback(&s.ForwardEnv, nil)
	fallback(&s.GuestPort, 22)
	fallback(&s.Shell, "bash -l")
	fallback(&s.SudoCommand, "sudo -E -H %c")
	fallback(&s.ExportCommandTemplate, `export %ENV_KEY%="%ENV_VALUE%"`)
	if s.Default.Username.State == Unset {
		s.Default.Username = set("vagrant", source.Pos{})
	}
	if s.Default.Port.State == Unset {
		s.Default.Port = s.GuestPort
	}
	s.Default.finalize()
}

var keyTypes = []string{"auto", "ed25519", "ecdsa256", "ecdsa384", "ecdsa521", "rsa"}

func (c *checker) ssh(scope string, s *SSHConnect) {
	for _, path := range s.PrivateKeyPath.V {
		if !c.isFile(path) {
			c.errorf(s.PrivateKeyPath.Pos, "%s.private_key_path: file %q does not exist", scope, path)
		}
	}
	c.wantFile(s.Config, scope+".config")
	if s.Paranoid.V != "" {
		c.warnf(s.Paranoid.Pos, "%s.paranoid is deprecated; use verify_host_key", scope)
	}
	if s.ConnectTimeout.V < 1 {
		c.errorf(s.ConnectTimeout.Pos, "%s.connect_timeout must be at least 1", scope)
	}
	if s.ConnectRetries.V < 0 {
		c.errorf(s.ConnectRetries.Pos, "%s.connect_retries must not be negative", scope)
	}
	if s.ConnectRetryDelay.V < 0 {
		c.errorf(s.ConnectRetryDelay.Pos, "%s.connect_retry_delay must not be negative", scope)
	}
	if !slices.Contains(keyTypes, s.KeyType.V) {
		c.errorf(s.KeyType.Pos, "%s.key_type %q is not supported; accepted: %s", scope, s.KeyType.V, strings.Join(keyTypes, ", "))
	}
}

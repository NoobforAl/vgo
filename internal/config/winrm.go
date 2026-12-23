// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// CommunicatorWinRM is the value of vm.communicator for a Windows machine.
const CommunicatorWinRM = "winrm"

// The values of winrm.transport.
const (
	// TransportNegotiate is NTLM over HTTP, with the messages sealed.
	TransportNegotiate = "negotiate"
	// TransportPlaintext is HTTP with Basic authentication: nothing is encrypted.
	TransportPlaintext = "plaintext"
	// TransportSSL is HTTPS with Basic authentication.
	TransportSSL = "ssl"
)

var winrmTransports = []string{TransportNegotiate, TransportPlaintext, TransportSSL}

// defaultWinRMPassword is what Vagrant boxes use. Everybody knows it, and
// masking it would mask every "vagrant" vgo prints.
const defaultWinRMPassword = "vagrant"

// WinRM holds the "winrm" settings.
type WinRM struct {
	Username            Value[string]
	Password            Value[string]
	Host                Value[string] // unset: this computer, over a forwarded port
	Port                Value[int]    // of the host
	GuestPort           Value[int]
	Transport           Value[string]
	SSLPeerVerification Value[bool]
	BasicAuthOnly       Value[bool]
	MaxTries            Value[int]
	RetryDelay          Value[int] // seconds
	Timeout             Value[int] // seconds without an answer before giving up
	ExecutionTimeLimit  Value[string]
	CodePage            Value[int] // accepted only as nil
}

var winrmFields = fields[WinRM]{
	key("username", func(w *WinRM) *Value[string] { return &w.Username }, readString),
	key("password", func(w *WinRM) *Value[string] { return &w.Password }, readString),
	key("host", func(w *WinRM) *Value[string] { return &w.Host }, readString),
	key("port", func(w *WinRM) *Value[int] { return &w.Port }, readInt),
	key("guest_port", func(w *WinRM) *Value[int] { return &w.GuestPort }, readInt),
	key("transport", func(w *WinRM) *Value[string] { return &w.Transport }, readName),
	key("ssl_peer_verification", func(w *WinRM) *Value[bool] { return &w.SSLPeerVerification }, readBool),
	key("basic_auth_only", func(w *WinRM) *Value[bool] { return &w.BasicAuthOnly }, readBool),
	key("max_tries", func(w *WinRM) *Value[int] { return &w.MaxTries }, readInt),
	key("retry_delay", func(w *WinRM) *Value[int] { return &w.RetryDelay }, readInt),
	key("timeout", func(w *WinRM) *Value[int] { return &w.Timeout }, readInt),
	key("execution_time_limit", func(w *WinRM) *Value[string] { return &w.ExecutionTimeLimit }, readString),
	key("codepage", func(w *WinRM) *Value[int] { return &w.CodePage }, readInt),
}

// RDP holds the "rdp" settings, which "vgo rdp" and "winrm-config" use.
type RDP struct {
	Port       Value[int] // used when the machine is not reached through this computer
	SearchPort Value[int] // the port of the guest a forwarded port is looked for
	Username   Value[string]
}

var rdpFields = fields[RDP]{
	key("port", func(r *RDP) *Value[int] { return &r.Port }, readInt),
	key("search_port", func(r *RDP) *Value[int] { return &r.SearchPort }, readInt),
	key("username", func(r *RDP) *Value[string] { return &r.Username }, readString),
}

// UsesWinRM reports whether the machine is reached with WinRM.
func (c *Config) UsesWinRM() bool { return c.VM.Communicator.V == CommunicatorWinRM }

// boxWinRMSettings say where the connection goes. A box is downloaded from
// others, so its Vagrantfile may not set them, as it may not send the SSH side
// of vgo anywhere but into the machine (ADR-034).
var boxWinRMSettings = []string{"host", "port"}

// written reports whether any winrm setting was written, and where.
func (w *WinRM) written() (source.Pos, bool) {
	for _, state := range []struct {
		written bool
		pos     source.Pos
	}{
		{w.Username.State != Unset, w.Username.Pos},
		{w.Password.State != Unset, w.Password.Pos},
		{w.Host.State != Unset, w.Host.Pos},
		{w.Port.State != Unset, w.Port.Pos},
		{w.GuestPort.State != Unset, w.GuestPort.Pos},
		{w.Transport.State != Unset, w.Transport.Pos},
		{w.SSLPeerVerification.State != Unset, w.SSLPeerVerification.Pos},
		{w.BasicAuthOnly.State != Unset, w.BasicAuthOnly.Pos},
		{w.MaxTries.State != Unset, w.MaxTries.Pos},
		{w.RetryDelay.State != Unset, w.RetryDelay.Pos},
		{w.Timeout.State != Unset, w.Timeout.Pos},
		{w.ExecutionTimeLimit.State != Unset, w.ExecutionTimeLimit.Pos},
	} {
		if state.written {
			return state.pos, true
		}
	}
	return source.Pos{}, false
}

func (w *WinRM) finalize() {
	// An explicit nil stays, and is refused, as in Vagrant.
	if w.Username.State == Unset {
		w.Username = set("vagrant", w.Username.Pos)
	}
	if w.Password.State == Unset {
		w.Password = set(defaultWinRMPassword, w.Password.Pos)
	}
	fallback(&w.Transport, TransportNegotiate)
	w.Transport.V = strings.TrimPrefix(w.Transport.V, ":") // HCL has no symbols
	port := 5985
	if w.Transport.V == TransportSSL {
		port = 5986
	}
	// Port stays unset unless written: what is forwarded decides it.
	fallback(&w.GuestPort, port)
	boolDefault(&w.SSLPeerVerification, true)
	boolDefault(&w.BasicAuthOnly, false)
	fallback(&w.MaxTries, 20)
	fallback(&w.RetryDelay, 2)
	fallback(&w.Timeout, 1800)
	fallback(&w.ExecutionTimeLimit, "PT2H")
}

func (r *RDP) finalize() {
	fallback(&r.Port, 3389)
	fallback(&r.SearchPort, 3389)
	fallback(&r.Username, "")
}

var (
	hostPattern = regexp.MustCompile(`^[A-Za-z0-9._:%-]+$`)
	// isoDuration is the part of ISO 8601 a scheduled task takes.
	isoDuration = regexp.MustCompile(`^P(\d+D)?(T(\d+H)?(\d+M)?(\d+S)?)?$`)
)

// winrm checks the winrm and rdp settings of a machine.
func (c *checker) winrm(cfg *Config) {
	w, r := &cfg.WinRM, &cfg.RDP
	port := func(v Value[int], name string) {
		if n, ok := v.Get(); ok && (n < 1 || n > 65535) {
			c.errorf(v.Pos, "%s %d is not within 1..65535", name, n)
		}
	}
	port(w.Port, "winrm.port")
	port(w.GuestPort, "winrm.guest_port")
	port(r.Port, "rdp.port")
	port(r.SearchPort, "rdp.search_port")

	text := func(v Value[string], name string) {
		if s, ok := v.Get(); ok && (s == "" || strings.ContainsFunc(s, unicode.IsControl)) {
			c.errorf(v.Pos, "%s must not be empty or hold control characters", name)
		}
	}
	text(w.Username, "winrm.username")
	if w.Username.State == Null {
		c.errorf(w.Username.Pos, "winrm.username cannot be nil")
	}
	if w.Password.State == Null {
		c.errorf(w.Password.Pos, "winrm.password cannot be nil")
	} else if strings.ContainsAny(w.Password.V, "\x00\r\n") {
		c.errorf(w.Password.Pos, "winrm.password must not hold line breaks")
	}
	if host, ok := w.Host.Get(); ok && !hostPattern.MatchString(host) {
		c.errorf(w.Host.Pos, "winrm.host must be a host name or an IP address")
	}
	transport := w.Transport.V
	if transport == "kerberos" {
		c.missingf(w.Transport.Pos, "winrm.transport \"kerberos\" is not implemented yet; accepted: %s", strings.Join(winrmTransports, ", "))
	} else if !slices.Contains(winrmTransports, transport) {
		c.errorf(w.Transport.Pos, "winrm.transport %q is not supported; accepted: %s",
			w.Transport.V, strings.Join(winrmTransports, ", "))
	}
	if w.MaxTries.V < 1 {
		c.errorf(w.MaxTries.Pos, "winrm.max_tries must be at least 1")
	}
	if w.RetryDelay.V < 0 {
		c.errorf(w.RetryDelay.Pos, "winrm.retry_delay must not be negative")
	}
	if w.Timeout.V < 1 {
		c.errorf(w.Timeout.Pos, "winrm.timeout must be at least 1")
	}
	if limit := w.ExecutionTimeLimit.V; !isoDuration.MatchString(limit) || strings.HasSuffix(limit, "T") || limit == "P" {
		c.errorf(w.ExecutionTimeLimit.Pos, `winrm.execution_time_limit must be a duration such as "PT2H" or "P1D"`)
	}
	if _, ok := w.CodePage.Get(); ok {
		c.missingf(w.CodePage.Pos, "winrm.codepage is not implemented yet: vgo always uses UTF-8")
	}

	switch pos, written := w.written(); {
	case written && !cfg.UsesWinRM() && pos.File != "":
		c.warnf(pos, `the winrm settings have no effect: vm.communicator is not "winrm"`)
	case w.BasicAuthOnly.V && transport == TransportNegotiate:
		c.warnf(w.BasicAuthOnly.Pos, `winrm.basic_auth_only has no effect with the transport "negotiate"; `+
			`set transport to "plaintext" or "ssl" for Basic authentication`)
	case w.SSLPeerVerification.State == Set && !w.SSLPeerVerification.V && transport != TransportSSL:
		c.warnf(w.SSLPeerVerification.Pos, `winrm.ssl_peer_verification only matters with the transport "ssl"`)
	}
}

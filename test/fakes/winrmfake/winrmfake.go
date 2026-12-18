// SPDX-License-Identifier: MIT

// Package winrmfake is a WinRM endpoint for tests: an HTTP server on 127.0.0.1
// that answers the WS-Management calls of a command shell. It runs nothing by
// itself; a Handler says what a command does.
//
// It takes Basic authentication only. It is not a Windows machine, and passing
// against it does not show that something works on one.
package winrmfake

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Command is a command line the client ran, with what it put on its standard
// input.
type Command struct {
	Line  string // as cmd.exe would read it
	Stdin []byte // complete, when the command reads its input
}

// Decoded is the script a PowerShell command line carries in base64, else "".
func (c Command) Decoded() string {
	_, rest, found := strings.Cut(c.Line, "::FromBase64String('")
	if !found {
		return ""
	}
	encoded, _, _ := strings.Cut(rest, "'")
	script, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	return string(script)
}

// bootstrapped reports whether the script of the command comes on its input.
func (c Command) bootstrapped() bool { return strings.Contains(c.Decoded(), "$vgoSecret = ") }

// Script is the PowerShell that runs: that of the command line, or the one sent
// on standard input. It is "" for a line of cmd.
func (c Command) Script() string {
	if !c.bootstrapped() {
		return c.Decoded()
	}
	lines := strings.Split(string(c.Stdin), "\r\n")
	if len(lines) < 2 {
		return ""
	}
	var script []byte
	for _, line := range lines[1:] {
		if line == "." {
			break
		}
		data, err := base64.StdEncoding.DecodeString(line)
		if err != nil {
			return ""
		}
		script = append(script, data...)
	}
	return string(script)
}

// Secret is the secret sent with a script on standard input.
func (c Command) Secret() string {
	if !c.bootstrapped() {
		return ""
	}
	first, _, _ := strings.Cut(string(c.Stdin), "\r\n")
	secret, err := base64.StdEncoding.DecodeString(first)
	if err != nil {
		return ""
	}
	return string(secret)
}

// Text is the command in a form a test can search: the script, or the line.
func (c Command) Text() string {
	if s := c.Script(); s != "" {
		return s
	}
	return c.Line
}

// readsInput reports whether the script reads standard input.
func (c Command) readsInput() bool { return strings.Contains(c.Decoded(), "[Console]::In.ReadLine()") }

// Result is what a command does.
type Result struct {
	Stdout, Stderr string
	Exit           int
}

// Handler runs a command. ctx ends when the client tells the command to end, or
// the server closes.
type Handler func(ctx context.Context, c Command) Result

// Options describes the endpoint.
type Options struct {
	User, Password string
	TLS            bool
	Handler        Handler // nil: every command succeeds and says nothing
	// Wait is how long a question for output waits before it is answered with
	// the fault of WinRM's operation timeout. Zero means one second.
	Wait time.Duration
}

// Server is the endpoint.
type Server struct {
	Host string
	Port int

	options Options
	server  *httptest.Server
	ctx     context.Context
	stop    context.CancelFunc

	mu        sync.Mutex
	next      int
	shells    map[string]bool
	commands  map[string]*running
	ran       []*running
	actions   []string
	auth      []string // the Authorization headers
	faults    map[string]string
	refusals  int // the number of requests still to be refused
	terminate int
}

type running struct {
	command Command
	ctx     context.Context
	stop    context.CancelFunc
	started bool
	closed  chan struct{} // input ended
	done    chan struct{}
	result  Result
}

// Start runs an endpoint until the test ends.
func Start(t testing.TB, o Options) *Server {
	t.Helper()
	if o.Wait == 0 {
		o.Wait = time.Second
	}
	s := &Server{
		options: o, shells: map[string]bool{}, commands: map[string]*running{}, faults: map[string]string{},
	}
	s.ctx, s.stop = context.WithCancel(context.Background())
	s.server = httptest.NewUnstartedServer(s)
	if o.TLS {
		s.server.StartTLS()
	} else {
		s.server.Start()
	}
	host, port, err := net.SplitHostPort(s.server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	s.Host = host
	if s.Port, err = strconv.Atoi(port); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.stop()
		s.server.Close()
	})
	return s
}

// Commands returns what was run, in order.
func (s *Server) Commands() []Command {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Command, len(s.ran))
	for i, r := range s.ran {
		out[i] = r.command
		out[i].Stdin = append([]byte(nil), r.command.Stdin...)
	}
	return out
}

// Actions returns the calls made, by their last word, such as "Create".
func (s *Server) Actions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.actions...)
}

// Authorizations returns the Authorization header of every request.
func (s *Server) Authorizations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.auth...)
}

// OpenShells is how many shells were made and not deleted.
func (s *Server) OpenShells() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.shells)
}

// Terminated is how often a command was told to end while it still ran.
func (s *Server) Terminated() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminate
}

// Fault makes every call of an action, such as "Create" or "Receive", answer
// with a SOAP fault. An empty reason ends that.
func (s *Server) Fault(action, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if reason == "" {
		delete(s.faults, action)
		return
	}
	s.faults[action] = reason
}

// Refuse answers the next n requests with "401 Unauthorized".
func (s *Server) Refuse(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refusals = n
}

// Hangup closes the connections of the clients, as a machine that goes down
// does.
func (s *Server) Hangup() { s.server.CloseClientConnections() }

type envelope struct {
	Action  string `xml:"Header>Action"`
	ShellID string `xml:"Header>SelectorSet>Selector"`
	Command struct {
		Line string `xml:"Command"`
	} `xml:"Body>CommandLine"`
	Stream struct {
		CommandID string `xml:"CommandId,attr"`
		End       string `xml:"End,attr"`
		Data      string `xml:",chardata"`
	} `xml:"Body>Send>Stream"`
	Receive struct {
		CommandID string `xml:"CommandId,attr"`
	} `xml:"Body>Receive>DesiredStream"`
	Signal struct {
		CommandID string `xml:"CommandId,attr"`
	} `xml:"Body>Signal"`
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.auth = append(s.auth, r.Header.Get("Authorization"))
	refuse := s.refusals > 0
	if refuse {
		s.refusals--
	}
	s.mu.Unlock()
	user, password, ok := r.BasicAuth()
	same := func(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
	if refuse || !ok || !same(user, s.options.User) || !same(password, s.options.Password) {
		w.Header().Set("WWW-Authenticate", `Basic realm="WSMAN"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var e envelope
	if err := xml.Unmarshal(body, &e); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	action := e.Action[strings.LastIndex(e.Action, "/")+1:]
	s.mu.Lock()
	s.actions = append(s.actions, action)
	reason, faulty := s.faults[action]
	s.mu.Unlock()
	if faulty {
		s.fault(w, "w:InternalError", "2147943645", reason)
		return
	}

	switch action {
	case "Create":
		s.mu.Lock()
		s.next++
		id := "SHELL-" + strconv.Itoa(s.next)
		s.shells[id] = true
		s.mu.Unlock()
		reply(w, "http://schemas.xmlsoap.org/ws/2004/09/transfer/CreateResponse",
			"<rsp:Shell><rsp:ShellId>"+id+"</rsp:ShellId></rsp:Shell>")
	case "Command":
		s.command(w, e)
	case "Send":
		s.input(w, e)
	case "Receive":
		s.receive(w, e)
	case "Signal":
		s.mu.Lock()
		if c := s.commands[e.Signal.CommandID]; c != nil {
			select {
			case <-c.done:
			default:
				s.terminate++
			}
			c.stop()
			s.startLocked(c)
		}
		s.mu.Unlock()
		reply(w, "http://schemas.microsoft.com/wbem/wsman/1/windows/shell/SignalResponse", "<rsp:SignalResponse/>")
	case "Delete":
		s.mu.Lock()
		delete(s.shells, e.ShellID)
		s.mu.Unlock()
		reply(w, "http://schemas.xmlsoap.org/ws/2004/09/transfer/DeleteResponse", "")
	default:
		s.fault(w, "a:ActionNotSupported", "2150858811", "unknown action "+action)
	}
}

func (s *Server) command(w http.ResponseWriter, e envelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.shells[e.ShellID] {
		s.fault(w, "w:InvalidSelectors", "2150858843", "there is no such shell")
		return
	}
	s.next++
	id := "COMMAND-" + strconv.Itoa(s.next)
	c := &running{command: Command{Line: e.Command.Line}, closed: make(chan struct{}), done: make(chan struct{})}
	c.ctx, c.stop = context.WithCancel(s.ctx)
	s.commands[id] = c
	s.ran = append(s.ran, c)
	if !c.command.readsInput() {
		s.startLocked(c)
	}
	reply(w, "http://schemas.microsoft.com/wbem/wsman/1/windows/shell/CommandResponse",
		"<rsp:CommandResponse><rsp:CommandId>"+id+"</rsp:CommandId></rsp:CommandResponse>")
}

// startLocked runs the handler of a command, once. s.mu is held.
func (s *Server) startLocked(c *running) {
	if c.started {
		return
	}
	c.started = true
	command := c.command
	go func() {
		defer close(c.done)
		if s.options.Handler != nil {
			c.result = s.options.Handler(c.ctx, command)
		}
	}()
}

func (s *Server) input(w http.ResponseWriter, e envelope) {
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(e.Stream.Data))
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.commands[e.Stream.CommandID]
	if err != nil || c == nil {
		s.fault(w, "w:InvalidSelectors", "2150858843", "there is no such command")
		return
	}
	if c.started && c.command.readsInput() {
		s.fault(w, "w:InternalError", "2147942432", "the input of the command is closed")
		return
	}
	c.command.Stdin = append(c.command.Stdin, data...)
	if e.Stream.End == "true" {
		s.startLocked(c)
	}
	reply(w, "http://schemas.microsoft.com/wbem/wsman/1/windows/shell/SendResponse", "<rsp:SendResponse/>")
}

func (s *Server) receive(w http.ResponseWriter, e envelope) {
	s.mu.Lock()
	c := s.commands[e.Receive.CommandID]
	s.mu.Unlock()
	if c == nil {
		s.fault(w, "w:InvalidSelectors", "2150858843", "there is no such command")
		return
	}
	select {
	case <-c.done:
	case <-time.After(s.options.Wait):
		s.fault(w, "w:TimedOut", "2150858793", "The WS-Management service cannot complete the operation "+
			"within the time specified in OperationTimeout.")
		return
	}
	var streams strings.Builder
	for name, text := range map[string]string{"stdout": c.result.Stdout, "stderr": c.result.Stderr} {
		if text != "" {
			fmt.Fprintf(&streams, `<rsp:Stream Name="%s">%s</rsp:Stream>`, name,
				base64.StdEncoding.EncodeToString([]byte(text)))
		}
	}
	reply(w, "http://schemas.microsoft.com/wbem/wsman/1/windows/shell/ReceiveResponse",
		"<rsp:ReceiveResponse>"+streams.String()+
			`<rsp:CommandState State="http://schemas.microsoft.com/wbem/wsman/1/windows/shell/CommandState/Done">`+
			"<rsp:ExitCode>"+strconv.Itoa(c.result.Exit)+"</rsp:ExitCode></rsp:CommandState></rsp:ReceiveResponse>")
}

const namespaces = ` xmlns:s="http://www.w3.org/2003/05/soap-envelope"` +
	` xmlns:a="http://schemas.xmlsoap.org/ws/2004/08/addressing"` +
	` xmlns:w="http://schemas.dmtf.org/wbem/wsman/1/wsman.xsd"` +
	` xmlns:f="http://schemas.microsoft.com/wbem/wsman/1/wsmanfault"` +
	` xmlns:rsp="http://schemas.microsoft.com/wbem/wsman/1/windows/shell"`

func reply(w http.ResponseWriter, action, body string) {
	answer(w, http.StatusOK, action, body)
}

func (s *Server) fault(w http.ResponseWriter, subcode, code, reason string) {
	var escaped strings.Builder
	_ = xml.EscapeText(&escaped, []byte(reason)) // a strings.Builder never fails
	answer(w, http.StatusInternalServerError, "http://schemas.dmtf.org/wbem/wsman/1/wsman/fault",
		"<s:Fault><s:Code><s:Value>s:Receiver</s:Value><s:Subcode><s:Value>"+subcode+"</s:Value></s:Subcode></s:Code>"+
			`<s:Reason><s:Text xml:lang="">`+escaped.String()+"</s:Text></s:Reason>"+
			`<s:Detail><f:WSManFault Code="`+code+`"><f:Message>`+escaped.String()+
			"</f:Message></f:WSManFault></s:Detail></s:Fault>")
}

func answer(w http.ResponseWriter, status int, action, body string) {
	w.Header().Set("Content-Type", "application/soap+xml;charset=UTF-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><s:Envelope`+namespaces+
		"><s:Header><a:Action>"+action+"</a:Action></s:Header><s:Body>"+body+"</s:Body></s:Envelope>")
}

// SPDX-License-Identifier: MIT

package winrm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes/winrmfake"
)

// says answers every command with the same result.
func says(r winrmfake.Result) winrmfake.Handler {
	return func(context.Context, winrmfake.Command) winrmfake.Result { return r }
}

func TestExecute(t *testing.T) {
	server, c, m := fake(t, winrmfake.Options{Handler: says(winrmfake.Result{Stdout: "out\r\n", Stderr: "bad\r\n", Exit: 7})})
	for range 2 {
		status, out, problem := run(t, c, core.GuestCommand{Line: "Get-Thing"})
		if status != 7 || out != "out\r\n" || problem != "bad\r\n" {
			t.Errorf("got %d, %q, %q", status, out, problem)
		}
	}
	commands := server.Commands()
	if len(commands) != 2 {
		t.Fatalf("ran %d commands", len(commands))
	}
	if line := commands[0].Line; !strings.HasPrefix(line, "powershell.exe -NoProfile -NonInteractive ") {
		t.Errorf("line = %q", line)
	}
	if script := commands[0].Script(); !strings.Contains(script, "\nGet-Thing\n") ||
		!strings.Contains(script, "exit $LASTEXITCODE") {
		t.Errorf("script = %q", script)
	}
	if len(commands[0].Stdin) != 0 {
		t.Errorf("a short command got input: %q", commands[0].Stdin)
	}
	if n := server.OpenShells(); n != 0 {
		t.Errorf("%d shells stay open", n)
	}
	if n := said(m, "encrypts nothing"); n != 1 {
		t.Errorf("warned %d times that nothing is encrypted", n)
	}
	for _, header := range server.Authorizations() {
		if !strings.HasPrefix(header, "Basic ") {
			t.Errorf("authorization %q", header)
		}
	}
}

func TestExecuteLongScript(t *testing.T) {
	server, c, _ := fake(t, winrmfake.Options{Handler: says(winrmfake.Result{})})
	line := "$x = '" + strings.Repeat("abcdefgh ", 20000) + "'"
	run(t, c, core.GuestCommand{Line: line})
	command := server.Commands()[0]
	if len(command.Line) > maxCommandLine {
		t.Errorf("the command line is %d long", len(command.Line))
	}
	if command.Script() != wrap(line) {
		t.Errorf("the script did not arrive whole: %d of %d bytes", len(command.Script()), len(wrap(line)))
	}
	for part := range strings.SplitSeq(string(command.Stdin), "\r\n") {
		if len(part) > 3000 {
			t.Fatalf("a line of input is %d long", len(part))
		}
	}
}

func TestExecuteElevated(t *testing.T) {
	server, c, _ := fake(t, winrmfake.Options{Handler: says(winrmfake.Result{Stdout: "done", Stderr: "note\r\n", Exit: 3})},
		`config.winrm.execution_time_limit = "PT5M"`)
	status, out, problem := run(t, c, core.GuestCommand{Line: "Install-Thing", Sudo: true})
	if status != 3 || out != "done" || problem != "note\r\n" {
		t.Errorf("got %d, %q, %q", status, out, problem)
	}
	command := server.Commands()[0]
	if command.Secret() != password {
		t.Errorf("secret = %q", command.Secret())
	}
	script := command.Script()
	for _, want := range []string{
		"$name = 'vgo-elevated-", "$user = 'vagrant'", "$limit = 'PT5M'", "Schedule.Service",
		"$command = '" + base64Text(wrap("Install-Thing")) + "'",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	for _, text := range []string{command.Line, command.Decoded(), script} {
		if strings.Contains(text, "s3cret") || strings.Contains(text, base64Text(password)) {
			t.Error("the password is in a script or a command line")
		}
	}
}

func TestElevatedThatDoesNotRun(t *testing.T) {
	_, c, _ := fake(t, winrmfake.Options{Handler: says(winrmfake.Result{
		Stderr: "before\r\n" + elevatedFailure + "Access is denied.\r\n", Exit: 1,
	})})
	var problem strings.Builder
	_, err := c.Execute(limited(t), core.GuestCommand{Line: "x", Sudo: true, Stderr: &problem})
	if !errors.Is(err, ErrElevated) || !strings.Contains(err.Error(), "Access is denied.") {
		t.Errorf("got %v", err)
	}
	if problem.String() != "before\r\n" {
		t.Errorf("stderr = %q", problem.String())
	}
}

func TestCmd(t *testing.T) {
	server, c, _ := fake(t, winrmfake.Options{Handler: says(winrmfake.Result{Stdout: "ok", Exit: 5})})
	var out strings.Builder
	status, err := c.Cmd(limited(t), `dir /b "C:\Program Files" & ver`, &out, nil)
	if err != nil || status != 5 || out.String() != "ok" {
		t.Errorf("got %d, %q, %v", status, out.String(), err)
	}
	if line := server.Commands()[0].Line; line != `dir /b "C:\Program Files" & ver` {
		t.Errorf("line = %q", line)
	}
	if _, err := c.Cmd(limited(t), "echo ]]>", nil, nil); !errors.Is(err, ErrCommandLine) {
		t.Errorf("got %v", err)
	}
}

func TestWrongPassword(t *testing.T) {
	server, c, _ := fake(t, winrmfake.Options{})
	server.Refuse(1000)
	_, err := c.Execute(limited(t), core.GuestCommand{Line: "x"})
	if !errors.Is(err, ErrAuthentication) || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("got %v", err)
	}
	// A refused login is not tried again by a command.
	if n := len(server.Authorizations()); n != 1 {
		t.Errorf("asked %d times", n)
	}
	ready, err := c.Ready(limited(t))
	if ready || err != nil {
		t.Errorf("Ready = %v, %v", ready, err)
	}
}

// The default transport authenticates with NTLM, which the fake refuses: what
// matters is that the password does not go out with it.
func TestNegotiateSendsNoPassword(t *testing.T) {
	server := winrmfake.Start(t, winrmfake.Options{User: "vagrant", Password: password})
	m := configured(t, `config.winrm.password = "`+password+`"`, "config.winrm.max_tries = 1")
	c := newCommunicator(m, &forwarder{port: server.Port})
	_, err := c.Execute(limited(t), core.GuestCommand{Line: "x"})
	if !errors.Is(err, ErrAuthentication) && !errors.Is(err, ErrConnect) {
		t.Errorf("got %v", err)
	}
	headers := server.Authorizations()
	if len(headers) == 0 {
		t.Fatal("nothing was asked")
	}
	for _, header := range headers {
		if !strings.HasPrefix(header, "Negotiate ") {
			t.Errorf("authorization %q", header)
		}
	}
	if said(m, "encrypts nothing") != 0 {
		t.Error("warned of clear text")
	}
}

func TestSSL(t *testing.T) {
	// The certificate of the fake is signed by nobody.
	_, c, _ := fake(t, winrmfake.Options{TLS: true}, "config.winrm.max_tries = 1")
	_, err := c.Execute(limited(t), core.GuestCommand{Line: "x"})
	if !errors.Is(err, ErrConnect) || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("got %v", err)
	}

	_, c, m := fake(t, winrmfake.Options{TLS: true}, "config.winrm.ssl_peer_verification = false")
	if status, _, _ := run(t, c, core.GuestCommand{Line: "x"}); status != 0 {
		t.Errorf("status = %d", status)
	}
	if said(m, "is not checked") != 1 {
		t.Errorf("no warning: %v", m.ui.Messages())
	}
}

func TestWaitReady(t *testing.T) {
	server, c, m := fake(t, winrmfake.Options{Handler: says(winrmfake.Result{})})
	ports := &forwarder{port: server.Port, stopped: 3}
	c.ports = ports
	server.Refuse(2)
	if err := c.WaitReady(limited(t)); err != nil {
		t.Fatal(err)
	}
	if ports.stopped != 0 {
		t.Errorf("did not wait for the machine to run")
	}
	if commands := server.Commands(); len(commands) != 1 || commands[0].Line != "hostname" {
		t.Errorf("ran %+v", commands)
	}
	for text, n := range map[string]int{
		"WinRM address: 127.0.0.1:": 1, "Warning: Authentication failure. Retrying...": 1,
		"Basic over HTTP, NOT encrypted": 1,
	} {
		if got := said(m, text); got != n {
			t.Errorf("%q said %d times", text, got)
		}
	}
}

func TestWaitReadyGivesUp(t *testing.T) {
	server, c, _ := fake(t, winrmfake.Options{})
	server.Fault("Create", "The WinRM service is starting.")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	err := c.WaitReady(ctx)
	if !errors.Is(err, ErrNotReady) || !errors.Is(err, ErrFault) {
		t.Errorf("got %v", err)
	}
}

// blocked is a handler whose commands go on until they are told to end.
func blocked(started chan<- struct{}) winrmfake.Handler {
	return func(ctx context.Context, _ winrmfake.Command) winrmfake.Result {
		started <- struct{}{}
		<-ctx.Done()
		return winrmfake.Result{Exit: 1}
	}
}

func TestCancelEndsTheCommand(t *testing.T) {
	started := make(chan struct{}, 4)
	server, c, _ := fake(t, winrmfake.Options{Handler: blocked(started), Wait: time.Minute})
	ctx, cancel := context.WithCancel(limited(t))
	go func() {
		<-started
		cancel()
	}()
	begin := time.Now()
	_, err := c.Execute(ctx, core.GuestCommand{Line: "Start-Sleep 600"})
	if !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("got %v", err)
	}
	if took := time.Since(begin); took > 30*time.Second {
		t.Errorf("took %v", took)
	}
	if server.Terminated() != 1 || server.OpenShells() != 0 {
		t.Errorf("%d commands told to end, %d shells open", server.Terminated(), server.OpenShells())
	}
}

// waitStep runs a function as the step of an action, which Ctrl-C interrupts.
type waitStep struct{ run func(context.Context) error }

func (w waitStep) Call(ctx context.Context, _ *action.Run, _ action.Next) error { return w.run(ctx) }

func TestInterruptEndsTheWait(t *testing.T) {
	_, c, _ := fake(t, winrmfake.Options{})
	c.ports = &forwarder{stopped: 1 << 30}
	interrupt := make(chan struct{})
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(interrupt)
	}()
	runner := action.Runner{Interrupt: interrupt}
	err := runner.Run(limited(t), &action.Run{}, action.Chain{{ID: "wait", New: func() action.Middleware {
		return waitStep{c.WaitReady}
	}}})
	if !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("got %v", err)
	}
}

// The library asks again at once when a question for output is answered with a
// fault; the command must end instead.
func TestFaultWhileReading(t *testing.T) {
	server, c, _ := fake(t, winrmfake.Options{})
	server.Fault("Receive", "The shell was not found.")
	_, err := c.Execute(limited(t), core.GuestCommand{Line: "x"})
	if !errors.Is(err, ErrDisconnected) || !errors.Is(err, ErrFault) ||
		!strings.Contains(err.Error(), "The shell was not found.") {
		t.Errorf("got %v", err)
	}
	receives := 0
	for _, a := range server.Actions() {
		if a == "Receive" {
			receives++
		}
	}
	if receives != 1 {
		t.Errorf("asked %d times", receives)
	}
}

// A command that says nothing for longer than one question for output is left
// open goes on.
func TestQuietCommand(t *testing.T) {
	_, c, _ := fake(t, winrmfake.Options{Wait: 20 * time.Millisecond, Handler: func(context.Context, winrmfake.Command) winrmfake.Result {
		time.Sleep(200 * time.Millisecond)
		return winrmfake.Result{Stdout: "at last"}
	}})
	if _, out, _ := run(t, c, core.GuestCommand{Line: "x"}); out != "at last" {
		t.Errorf("got %q", out)
	}
}

func TestSilentMachine(t *testing.T) {
	started := make(chan struct{}, 4)
	_, c, _ := fake(t, winrmfake.Options{Handler: blocked(started), Wait: time.Minute})
	c.operation, c.slack, c.silence, c.grace = time.Second, 100*time.Millisecond, 2*time.Second, time.Second
	_, err := c.Execute(limited(t), core.GuestCommand{Line: "x"})
	if !errors.Is(err, ErrSilent) {
		t.Errorf("got %v", err)
	}
}

func TestLocate(t *testing.T) {
	for _, tt := range []struct {
		name    string
		lines   []string
		forward int
		want    string
		err     error
	}{
		{name: "forwarded", forward: 55985, want: "127.0.0.1:55985"},
		{name: "forwarded wins over port", lines: []string{"config.winrm.port = 1234"}, forward: 2200, want: "127.0.0.1:2200"},
		{name: "port when nothing forwards", lines: []string{"config.winrm.port = 1234"}, want: "127.0.0.1:1234"},
		{name: "nothing forwards", err: ErrNoPort},
		{name: "another host", lines: []string{`config.winrm.host = "10.0.0.5"`}, forward: 55985, want: "10.0.0.5:5985"},
		{
			name: "another host and port", want: "win.example:15986",
			lines: []string{`config.winrm.host = "win.example"`, "config.winrm.port = 15986", "config.winrm.transport = :ssl"},
		},
		{name: "this computer by name", lines: []string{`config.winrm.host = "localhost"`}, forward: 55985, want: "localhost:55985"},
		{name: "ssh settings are not used", lines: []string{`config.ssh.host = "10.9.9.9"`}, forward: 55985, want: "127.0.0.1:55985"},
	} {
		m := configured(t, tt.lines...)
		at, err := Locate(t.Context(), m, &forwarder{port: tt.forward})
		switch {
		case !errors.Is(err, tt.err):
			t.Errorf("%s: %v", tt.name, err)
		case tt.err == nil && at.String() != tt.want:
			t.Errorf("%s: %s, want %s", tt.name, at, tt.want)
		}
	}
	at, err := Locate(t.Context(), configured(t), &forwarder{stopped: 1})
	if at != nil || err != nil {
		t.Errorf("a machine that does not run: %v, %v", at, err)
	}
}

func TestQuote(t *testing.T) {
	if got, want := Quote("a'b‘c’d\n$x"), "'a''b‘‘c’’d\n$x'"; got != want {
		t.Errorf("got %q", got)
	}
}

func TestSettingsReachTheClient(t *testing.T) {
	m := configured(t, "config.winrm.timeout = 20", "config.winrm.retry_delay = 7", `config.winrm.transport = "ssl"`)
	c := newCommunicator(m, &forwarder{port: 1})
	if c.operation != 20*time.Second || c.silence != 20*time.Second || c.retryDelay != 7*time.Second {
		t.Errorf("got %v %v %v", c.operation, c.silence, c.retryDelay)
	}
	if m.cfg.WinRM.GuestPort.V != 5986 || m.cfg.WinRM.Transport.V != config.TransportSSL {
		t.Errorf("guest port %d, transport %q", m.cfg.WinRM.GuestPort.V, m.cfg.WinRM.Transport.V)
	}
}

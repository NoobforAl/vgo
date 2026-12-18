// SPDX-License-Identifier: MIT

package winrm

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	winrmlib "github.com/masterzen/winrm"
	"github.com/masterzen/winrm/soap"

	"github.com/NoobforAl/vgo/internal/config"
)

const (
	// envelopeSize is the largest message asked of the machine, the library's
	// default.
	envelopeSize = 153600
	// receiveAction asks for the output of a command.
	receiveAction = "/windows/shell/Receive"
	// operationTimeout is the fault of a question for output that found none.
	operationTimeout = "2150858793"
)

// transport is how the library's messages reach the machine. The protocol and
// the authentication are the library's; this adds three things to them:
//
//   - Questions for output go over a connection of their own. NTLM binds a
//     login to one connection, on which a question that waits for output would
//     hold up the input of the command and its termination.
//   - A SOAP fault becomes an error. The library otherwise asks again at once,
//     for ever, when a question for output is answered with a fault.
//   - A machine that stops answering ends the command after winrm.timeout.
type transport struct {
	control, receive winrmlib.Transporter

	address string
	kind    string // winrm.transport
	limit   time.Duration

	mu      sync.Mutex
	failing time.Time // since when nothing has been answered
}

// noProxy keeps the password from a proxy named in the environment: the
// machine is reached directly, as with SSH.
func noProxy(*http.Request) (*url.URL, error) { return nil, nil } //nolint:nilnil // no proxy

func newTransport(kind, address string, limit time.Duration) *transport {
	one := func() winrmlib.Transporter {
		if kind == config.TransportNegotiate {
			return winrmlib.NewClientNTLMWithProxyFunc(noProxy)
		}
		return winrmlib.NewClientWithProxyFunc(noProxy)
	}
	return &transport{control: one(), receive: one(), address: address, kind: kind, limit: limit}
}

// Transport implements winrm.Transporter.
func (t *transport) Transport(endpoint *winrmlib.Endpoint) error {
	for _, one := range []winrmlib.Transporter{t.control, t.receive} {
		if err := one.Transport(endpoint); err != nil {
			return fmt.Errorf("prepare the connection: %w", err)
		}
	}
	return nil
}

// Post implements winrm.Transporter.
func (t *transport) Post(client *winrmlib.Client, message *soap.SoapMessage) (string, error) {
	output := strings.Contains(message.String(), receiveAction)
	over := t.control
	if output {
		over = t.receive
	}
	asked := time.Now()
	body, err := over.Post(client, message)

	t.mu.Lock()
	defer t.mu.Unlock()
	if err != nil {
		if t.failing.IsZero() {
			t.failing = asked
		}
		if time.Since(t.failing) >= t.limit {
			// Not wrapped: the library asks again after a timeout of HTTP.
			return "", ErrSilent.With("seconds", int(t.limit/time.Second))
		}
		if refused(err) {
			return "", ErrAuthentication.With("address", t.address).With("transport", t.kind)
		}
		return "", ErrConnect.With("address", t.address).Wrap(err)
	}
	t.failing = time.Time{}

	f, ok := fault(body)
	if !ok || output && f.timedOut() {
		return body, nil
	}
	return "", ErrFault.With("reason", f.String())
}

// refused reports whether an error of the library is a refused login.
func refused(err error) bool {
	text := err.Error()
	for _, said := range []string{"http response error: 401", "http error 401", "returned HTTP 401"} {
		if strings.Contains(text, said) {
			return true
		}
	}
	return false
}

// soapFault is the part of a SOAP fault that says what was wrong.
type soapFault struct {
	Code   string `xml:"Code>Subcode>Value"`
	Reason string `xml:"Reason>Text"`
	WSMan  struct {
		Code    string `xml:"Code,attr"`
		Message string `xml:"Message"`
	} `xml:"Detail>WSManFault"`
}

func fault(body string) (soapFault, bool) {
	if !strings.Contains(body, "Fault") {
		return soapFault{}, false
	}
	var answer struct {
		Fault *soapFault `xml:"Body>Fault"`
	}
	if err := xml.Unmarshal([]byte(body), &answer); err != nil || answer.Fault == nil {
		return soapFault{}, false
	}
	return *answer.Fault, true
}

func (f soapFault) timedOut() bool {
	return f.WSMan.Code == operationTimeout || strings.HasSuffix(f.Code, "TimedOut")
}

func (f soapFault) String() string {
	for _, text := range []string{f.WSMan.Message, f.Reason, f.Code} {
		if text = strings.Join(strings.Fields(text), " "); text != "" {
			return text
		}
	}
	return "a fault without a description"
}

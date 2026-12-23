// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package ssh

import (
	"context"
	"io"
	"sync"
	"time"

	xssh "golang.org/x/crypto/ssh"
)

// A session channel is driven by hand: x/crypto's Session waits for the channel
// to close, which a program left running in the background can put off for ever.
// Vagrant closes it once the exit status has come.

type ptyRequest struct {
	Term                         string
	Columns, Rows, Width, Height uint32
	Modes                        string
}

type envRequest struct{ Name, Value string }

type execRequest struct{ Command string }

type exitStatusRequest struct{ Status uint32 }

type exitSignalRequest struct {
	Signal     string
	CoreDumped bool
	Message    string
	Language   string
}

// session is one channel that runs one program.
type session struct {
	channel  xssh.Channel
	requests <-chan *xssh.Request
}

func (conn *connection) openSession() (*session, error) {
	channel, requests, err := conn.client.OpenChannel("session", nil)
	if err != nil {
		return nil, ErrChannel.With("what", "a new session").Wrap(err)
	}
	return &session{channel: channel, requests: requests}, nil
}

// untilAnswered closes the connection if ctx ends before the function it returns
// is called. Opening a session waits for answers of the server, which the SSH
// library cannot stop doing, and a machine that froze after the login gives
// none. The function turns the failure that follows into the reason.
func untilAnswered(ctx context.Context, conn *connection) (answered func(error) error) {
	stop := context.AfterFunc(ctx, conn.close)
	return func(err error) error {
		stop()
		if ended := stopped(ctx); err != nil && ended != nil {
			return ended
		}
		return err
	}
}

// request sends a request and reports whether the server granted it.
func (s *session) request(name string, payload any) (bool, error) {
	var data []byte
	if payload != nil {
		data = xssh.Marshal(payload)
	}
	ok, err := s.channel.SendRequest(name, true, data)
	if err != nil {
		return false, ErrDisconnected.Wrap(err)
	}
	return ok, nil
}

// exit is how a program ended.
type exit struct {
	status int
	ended  bool   // an exit status arrived
	signal string // the signal that killed it
}

// wait sends input, copies the output and returns once the program has ended.
// Both writers must accept writes from another goroutine until wait returns.
func (c *Communicator) wait(ctx context.Context, conn *connection, s *session, input io.Reader, stdout, stderr io.Writer) (exit, error) {
	// Ending the context closes the channel, and drops the whole connection if
	// that gets no answer: a hung one answers no polite request.
	finished := make(chan struct{})
	defer close(finished)
	stop := context.AfterFunc(ctx, func() {
		_ = s.channel.Close()
		select {
		case <-finished:
		case <-time.After(c.exitGrace):
			conn.close()
		}
	})
	defer stop()

	var copies sync.WaitGroup
	copies.Go(func() { _, _ = io.Copy(stdout, s.channel) })
	copies.Go(func() { _, _ = io.Copy(stderr, s.channel.Stderr()) })
	copied := make(chan struct{})
	go func() { copies.Wait(); close(copied) }()

	sent := make(chan error, 1)
	go func() {
		var err error
		if input != nil {
			_, err = io.Copy(s.channel, input)
		}
		if closeErr := s.channel.CloseWrite(); err == nil {
			err = closeErr
		}
		sent <- err
	}()

	var result exit
	for request := range s.requests {
		switch request.Type {
		case "exit-status":
			var status exitStatusRequest
			if xssh.Unmarshal(request.Payload, &status) == nil {
				result.status, result.ended = int(status.Status), true
			}
		case "exit-signal":
			var signal exitSignalRequest
			if xssh.Unmarshal(request.Payload, &signal) == nil {
				result.signal = signal.Signal
			}
		default:
			if request.WantReply {
				_ = request.Reply(false, nil)
			}
			continue
		}
		break
	}
	if result.ended || result.signal != "" {
		// What the program wrote may still be on its way; a program left in the
		// background must not hold vgo back.
		grace := time.NewTimer(c.exitGrace)
		defer grace.Stop()
		select {
		case <-copied:
		case <-grace.C:
		}
	}
	_ = s.channel.Close() // already closed if the server did it
	go xssh.DiscardRequests(s.requests)
	<-copied
	inputErr := <-sent

	switch {
	case stopped(ctx) != nil && !result.ended:
		return result, stopped(ctx)
	case result.ended:
		return result, nil
	case !conn.ping(aliveWait):
		return result, ErrDisconnected.Wrap(inputErr)
	case result.signal != "":
		return result, ErrNoExitStatus.With("signal", " (signal "+result.signal+")")
	default:
		return result, ErrNoExitStatus.With("signal", "")
	}
}

package main

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
)

const waitingForCleanup = "Waiting for cleanup before exiting. Press Ctrl-C again to stop at once."

// interrupts decides what Ctrl-C does. It cancels the context, unless the
// running command can stop safely: then the first one only closes safe.
type interrupts struct {
	cancel context.CancelFunc
	safe   chan struct{}
	safely atomic.Bool
	once   sync.Once
}

func newInterrupts(cancel context.CancelFunc) *interrupts {
	return &interrupts{cancel: cancel, safe: make(chan struct{})}
}

// stopSafely says that the running command watches the safe channel.
func (i *interrupts) stopSafely() { i.safely.Store(true) }

// watch handles signals until one cancels the context or done is closed. It then
// calls release, after which the next Ctrl-C ends the process.
func (i *interrupts) watch(signals <-chan os.Signal, done <-chan struct{}, say func(string), release func()) {
	defer release()
	for {
		select {
		case <-done:
			return
		case <-signals:
		}
		asked := false
		if i.safely.Load() {
			i.once.Do(func() {
				asked = true
				close(i.safe)
				say(waitingForCleanup)
			})
		}
		if !asked {
			i.cancel()
			return
		}
	}
}

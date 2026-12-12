package main

import (
	"context"
	"os"
	"testing"
	"time"
)

func start(t *testing.T, safely bool) (context.Context, *interrupts, chan os.Signal, chan string, chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	i := newInterrupts(cancel)
	if safely {
		i.stopSafely()
	}
	signals := make(chan os.Signal)
	said := make(chan string, 1)
	released := make(chan struct{})
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go i.watch(signals, done, func(s string) { said <- s }, func() { close(released) })
	return ctx, i, signals, said, released
}

func await[T any](t *testing.T, what string, c <-chan T) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for " + what)
	}
}

func TestFirstCtrlCCancelsAnOrdinaryCommand(t *testing.T) {
	ctx, i, signals, _, released := start(t, false)
	signals <- os.Interrupt
	await(t, "release", released)
	await(t, "cancel", ctx.Done())
	select {
	case <-i.safe:
		t.Error("an ordinary command was asked to stop safely")
	default:
	}
}

func TestSecondCtrlCCancelsASafeCommand(t *testing.T) {
	ctx, i, signals, said, released := start(t, true)
	signals <- os.Interrupt
	await(t, "the message", said)
	await(t, "the safe stop", i.safe)
	if ctx.Err() != nil {
		t.Fatal("the first Ctrl-C cancelled the context")
	}
	signals <- os.Interrupt
	await(t, "release", released)
	await(t, "cancel", ctx.Done())
}

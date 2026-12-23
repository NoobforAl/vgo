package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func control(t *testing.T, f *os.File, request uintptr, value *uint32) {
	t.Helper()
	// #nosec G103 -- the kernel reads or writes one number
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), request, uintptr(unsafe.Pointer(value))); errno != 0 {
		t.Fatal(errno)
	}
}

// terminal opens a pseudo terminal: what the user types and sees, and what the
// program reads.
func terminal(t *testing.T) (user, program *os.File) {
	t.Helper()
	user, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo terminals here: %v", err)
	}
	var number, unlock uint32
	control(t, user, syscall.TIOCSPTLCK, &unlock)
	control(t, user, syscall.TIOCGPTN, &number)
	program, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	return user, program
}

func echoes(t *testing.T, f *os.File) bool {
	t.Helper()
	var s [64]uint32 // larger than a termios
	control(t, f, syscall.TCGETS, &s[0])
	return s[3]&syscall.ECHO != 0
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("waited in vain: " + what)
		}
	}
}

func TestAskSecretOnATerminal(t *testing.T) {
	user, program := terminal(t)
	var out bytes.Buffer
	u := New(Basic, Config{In: program, Out: &out, InTTY: true})
	type result struct {
		answer []byte
		err    error
	}
	ask := func(ctx context.Context) <-chan result {
		c := make(chan result, 1)
		go func() {
			answer, err := u.AskSecret(ctx, "Password: ")
			c <- result{answer, err}
		}()
		waitFor(t, "the echo goes off", func() bool { return !echoes(t, program) })
		return c
	}

	answered := ask(t.Context())
	if _, err := user.WriteString("hush\n"); err != nil {
		t.Fatal(err)
	}
	if got := <-answered; got.err != nil || string(got.answer) != "hush" || !echoes(t, program) {
		t.Errorf("answer %q, %v, echo %v", got.answer, got.err, echoes(t, program))
	}
	// Something has to be shown, or the read would wait for ever.
	if _, err := program.WriteString("end"); err != nil {
		t.Fatal(err)
	}
	shown := make([]byte, 100)
	if n, err := user.Read(shown); err != nil || string(shown[:n]) != "end" {
		t.Errorf("the terminal shows %q, %v", shown[:n], err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	answered = ask(ctx)
	cancel()
	if got := <-answered; !errors.Is(got.err, context.Canceled) || !echoes(t, program) {
		t.Errorf("interrupted: %v, echo %v", got.err, echoes(t, program))
	}
	// Ends the read that was left behind.
	if _, err := user.WriteString("\n"); err != nil {
		t.Fatal(err)
	}
}

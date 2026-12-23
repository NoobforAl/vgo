package ui

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAskSecret(t *testing.T) {
	var out bytes.Buffer
	cfg := Config{In: strings.NewReader(""), Out: &out, InTTY: true,
		ReadSecret: func(context.Context) ([]byte, error) { return []byte("hush"), nil }}
	got, err := New(Basic, cfg).Prefixed("web").AskSecret(t.Context(), "Password: ")
	if err != nil || string(got) != "hush" {
		t.Errorf("answer %q, %v", got, err)
	}
	if out.String() != "    web: Password: \n" {
		t.Errorf("said %q", out.String())
	}

	// A password is never read where it could be shown.
	for name, c := range map[string]Config{
		"no terminal":           {In: strings.NewReader("hush\n"), Out: &out, InTTY: false},
		"input that is no file": {In: strings.NewReader("hush\n"), Out: &out, InTTY: true},
	} {
		if _, err := New(Basic, c).AskSecret(t.Context(), "Password: "); !errors.Is(err, ErrNotInteractive) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

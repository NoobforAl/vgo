package install

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/NoobforAl/vgo/internal/process/processtest"
)

func TestTools(t *testing.T) {
	var names []string
	for _, tool := range Tools() {
		names = append(names, tool.Name)
		if len(tool.Notes) == 0 {
			t.Errorf("%s has no notes", tool.Name)
		}
		if (tool.wingetID == "") == (tool.cmdlet == "") {
			t.Errorf("%s needs exactly one of a winget package and a cmdlet", tool.Name)
		}
		got, err := Lookup(tool.Name)
		if err != nil || got.Name != tool.Name {
			t.Errorf("Lookup(%q) = %v, %v", tool.Name, got.Name, err)
		}
	}
	if want := []string{"virtualbox", "docker", "hyperv", "openssh"}; !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}
}

func TestEncodeCommand(t *testing.T) {
	// The values PowerShell's [Convert]::ToBase64String gives for UTF-16LE.
	for in, want := range map[string]string{"dir": "ZABpAHIA", "é€": "6QCsIA=="} {
		if got := encodeCommand(in); got != want {
			t.Errorf("encodeCommand(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestElevates(t *testing.T) {
	for _, tool := range Tools() {
		for _, admin := range []bool{true, false} {
			want := tool.cmdlet != "" && !admin
			if got := tool.Plan(Options{Admin: admin}).Elevates(); got != want {
				t.Errorf("%s admin=%v: Elevates = %v", tool.Name, admin, got)
			}
		}
	}
}

func TestRunPassesOnCancellation(t *testing.T) {
	tool, err := Lookup("docker")
	if err != nil {
		t.Fatal(err)
	}
	fake := &processtest.Fake{
		Paths: map[string]string{"winget": "winget"},
		Responses: map[string]processtest.Response{
			"winget install --id Docker.DockerDesktop --exact": {Err: context.Canceled},
		},
	}
	job, err := tool.Plan(Options{}).Prepare(fake)
	if err != nil {
		t.Fatal(err)
	}
	_, err = job.Run(context.Background(), nil, nil, nil)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrRunFailed) {
		t.Errorf("err = %v", err)
	}
}

package fakes_test

import (
	"os/exec"
	"strings"
	"testing"
)

func TestNotInTheShippedBinary(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", "github.com/NoobforAl/vgo/cmd/vgo").Output()
	if err != nil {
		t.Fatal(err)
	}
	deps := string(out)
	if !strings.Contains(deps, "github.com/NoobforAl/vgo/internal/cli\n") {
		t.Fatalf("this does not look like the dependencies of vgo:\n%s", deps)
	}
	if strings.Contains(deps, "github.com/NoobforAl/vgo/test/") {
		t.Error("the vgo binary depends on test code")
	}
}

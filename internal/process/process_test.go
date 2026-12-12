package process

import (
	"context"
	"runtime"
	"strings"
	"testing"
)

func TestShieldedProgramStillRunsAndReports(t *testing.T) {
	c := Command{Path: "sh", Args: []string{"-c", "echo out; exit 3"}, Shield: true}
	if runtime.GOOS == "windows" {
		c = Command{Path: "cmd", Args: []string{"/c", "echo out& exit 3"}, Shield: true}
	}
	res, err := Exec{}.Run(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 3 || !strings.Contains(string(res.Stdout), "out") {
		t.Errorf("exit %d, output %q", res.ExitCode, res.Stdout)
	}
}

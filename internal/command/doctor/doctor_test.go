package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process/processtest"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

func invocation(t *testing.T, runner *processtest.Fake, args ...string) (*cli.Invocation, *uitest.Recorder) {
	t.Helper()
	root := t.TempDir()
	rec := &uitest.Recorder{}
	env := map[string]string{"VGO_HOME": filepath.Join(root, "home")}
	return &cli.Invocation{
		Args:   args,
		UI:     rec,
		Runner: runner,
		Platform: platform.Platform{
			OS:          "linux",
			Arch:        "amd64",
			LookupEnv:   func(k string) (string, bool) { v, ok := env[k]; return v, ok },
			UserHomeDir: func() (string, error) { return root, nil },
			Getwd:       func() (string, error) { return root, nil },
			DiskFree:    func(string) (uint64, error) { return 100 << 30, nil },
			IsAdmin:     func() (bool, error) { return false, nil },
		},
	}, rec
}

func dockerRunner() *processtest.Fake {
	return &processtest.Fake{
		Paths: map[string]string{"docker": "/usr/bin/docker"},
		Responses: map[string]processtest.Response{
			"/usr/bin/docker --version":                            {Stdout: "Docker version 29.0.0\n"},
			"/usr/bin/docker version --format {{.Server.Version}}": {Stdout: "29.0.0\n"},
		},
	}
}

func TestCommand(t *testing.T) {
	c := Command()
	if c.Name != "doctor" || !c.Primary || c.Synopsis == "" || c.Run == nil {
		t.Fatalf("unexpected command entry: %+v", c)
	}
}

func TestRunSucceeds(t *testing.T) {
	inv, rec := invocation(t, dockerRunner())
	code, err := Command().Run(context.Background(), inv)
	if err != nil || code != 0 {
		t.Fatalf("code %d, err %v\n%s", code, err, rec.Text())
	}
	if !strings.Contains(rec.Text("success"), "provider: usable providers: docker") {
		t.Errorf("missing provider line:\n%s", rec.Text())
	}
	machine := rec.Text("machine")
	if !strings.Contains(machine, "doctor-check,docker-daemon,ok,Docker daemon 29.0.0") ||
		!strings.Contains(machine, "doctor-check,project-config,skip,no Vagrantfile here or in any directory above") {
		t.Errorf("machine records:\n%s", machine)
	}
}

func TestRunFailsWhenACheckFails(t *testing.T) {
	inv, rec := invocation(t, &processtest.Fake{})
	code, err := Command().Run(context.Background(), inv)
	if err != nil || code != 1 {
		t.Fatalf("code %d, err %v", code, err)
	}
	if !strings.Contains(rec.Text("error"), "no usable provider") {
		t.Errorf("errors: %s", rec.Text("error"))
	}
	if !strings.Contains(rec.Text("detail"), "fix: ") {
		t.Errorf("no fix printed: %s", rec.Text())
	}
}

func TestRunDoesNotCreateDirectories(t *testing.T) {
	inv, _ := invocation(t, dockerRunner())
	if _, err := Command().Run(context.Background(), inv); err != nil {
		t.Fatal(err)
	}
	root, _ := inv.Platform.UserHomeDir()
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("doctor changed the directory: %v %v", entries, err)
	}
}

func TestHelpAndBadOptions(t *testing.T) {
	inv, rec := invocation(t, &processtest.Fake{}, "--help")
	code, err := Command().Run(context.Background(), inv)
	if err != nil || code != 0 || !strings.Contains(rec.Text(), usage) {
		t.Fatalf("help: code %d, err %v, %q", code, err, rec.Text())
	}
	for _, arg := range []string{"--nope", "extra"} {
		inv, _ := invocation(t, &processtest.Fake{}, arg)
		if _, err := Command().Run(context.Background(), inv); !errors.Is(err, cli.ErrInvalidOptions) {
			t.Errorf("%s: err %v", arg, err)
		}
	}
}

func TestRunInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	inv, rec := invocation(t, &processtest.Fake{})
	code, err := Command().Run(ctx, inv)
	if code != 1 || !errors.Is(err, context.Canceled) || rec.Text() != "" {
		t.Fatalf("code %d, err %v, %q", code, err, rec.Text())
	}
}

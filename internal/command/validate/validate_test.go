package validate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

func invoke(t *testing.T, vagrantfile string, args ...string) (int, *uitest.Recorder, *secrets.Scrubber, error) {
	t.Helper()
	root := t.TempDir()
	if vagrantfile != "" {
		if err := os.WriteFile(filepath.Join(root, "Vagrantfile"), []byte(vagrantfile), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rec, scrubber := &uitest.Recorder{}, &secrets.Scrubber{}
	env := map[string]string{"VGO_HOME": filepath.Join(root, "home")}
	code, err := Command().Run(context.Background(), &cli.Invocation{
		Args:     args,
		UI:       rec,
		Scrubber: scrubber,
		Platform: platform.Platform{
			OS:          "linux",
			LookupEnv:   func(k string) (string, bool) { v, ok := env[k]; return v, ok },
			UserHomeDir: func() (string, error) { return root, nil },
			Getwd:       func() (string, error) { return root, nil },
		},
	})
	return code, rec, scrubber, err
}

func file(body string) string {
	return "Vagrant.configure(\"2\") do |c|\n" + body + "\nend\n"
}

func TestValid(t *testing.T) {
	code, rec, _, err := invoke(t, file(`c.vm.box = "a"`))
	if code != 0 || err != nil {
		t.Fatal(code, err)
	}
	if got := rec.Text("info"); got != "Vagrantfile validated successfully." {
		t.Errorf("got %q", got)
	}
}

func TestInvalidReportsNoSuccess(t *testing.T) {
	code, rec, _, err := invoke(t, file("c.vm.box = \"a\"\nc.vm.hostname = \"bad name\""))
	if code != 1 || !errors.Is(err, load.ErrInvalidConfig) || !strings.Contains(err.Error(), "hostname") {
		t.Fatal(code, err)
	}
	if strings.Contains(rec.Text(), "successfully") {
		t.Errorf("claimed success: %s", rec.Text())
	}
}

func TestSensitiveValuesAreScrubbed(t *testing.T) {
	_, _, scrubber, _ := invoke(t, file("c.vagrant.sensitive = \"hunter2\"\nc.vm.colour = 1"))
	if got := scrubber.Scrub("hunter2"); got != "*****" {
		t.Errorf("got %q", got)
	}
}

func TestIgnoreProvider(t *testing.T) {
	body := "c.vm.box = \"a\"\nc.vm.provider \"virtualbox\" do |v|\n  v.customize \"nope\", [\"modifyvm\"]\nend"
	if code, _, _, err := invoke(t, file(body)); code != 1 || err == nil {
		t.Fatalf("the provider settings should be invalid: %d %v", code, err)
	}
	if code, _, _, err := invoke(t, file(body), "--ignore-provider"); code != 0 || err != nil {
		t.Errorf("got %d %v", code, err)
	}
}

func TestNoProjectAndExtraArguments(t *testing.T) {
	if _, _, _, err := invoke(t, ""); !errors.Is(err, load.ErrNoEnvironment) {
		t.Errorf("got %v", err)
	}
	if _, _, _, err := invoke(t, file(""), "web"); !errors.Is(err, cli.ErrInvalidOptions) {
		t.Errorf("got %v", err)
	}
}

func TestHelp(t *testing.T) {
	code, rec, _, err := invoke(t, "", "-h")
	if code != 0 || err != nil || !strings.Contains(rec.Text(), "--ignore-provider") {
		t.Error(code, err, rec.Text())
	}
}

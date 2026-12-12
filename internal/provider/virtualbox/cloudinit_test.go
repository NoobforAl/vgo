// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

const cloud = `  config.vm.cloud_init content_type: "text/cloud-config", inline: "packages: [curl]\n"
  config.vm.cloud_init :user_data do |ci|
    ci.content_type = "text/x-shellscript"
    ci.path = "setup.sh"
    ci.content_disposition_filename = "setup.sh"
  end`

// seed returns the image in the DVD drive of the only machine.
func (h *harness) seed() string {
	h.t.Helper()
	for _, line := range h.only().extra["devices"] {
		if p := strings.Split(line, "|"); strings.HasSuffix(p[4], ".iso") {
			return p[4]
		}
	}
	return ""
}

func cloudUp(t *testing.T, body string) *harness {
	t.Helper()
	h := newHarness(t, configured(body))
	h.withDisks()
	h.addBox()
	if err := os.WriteFile(filepath.Join(h.project, "setup.sh"), []byte("#!/bin/sh\ntrue\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.up()
	return h
}

func TestCloudInitSeed(t *testing.T) {
	h := cloudUp(t, cloud)
	seed := h.seed()
	if filepath.Dir(seed) != h.machine().Data().Dir() {
		t.Fatalf("seed = %q", seed)
	}
	image, err := os.ReadFile(seed)
	if err != nil {
		t.Fatal(err)
	}
	label, files := readISO(t, image, 2)
	id := h.only().id
	if label != "cidata" || files["meta-data"] != "---\ninstance-id: i-"+strings.ReplaceAll(id, "-", "")+"\n" {
		t.Errorf("label %q, meta-data %q", label, files["meta-data"])
	}

	// The user data is a MIME message with one part for each entry.
	message, err := mail.ReadMessage(strings.NewReader(files["user-data"]))
	if err != nil {
		t.Fatal(err)
	}
	kind, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/mixed" || message.Header.Get("MIME-Version") != "1.0" {
		t.Fatalf("Content-Type %q, %v", kind, err)
	}
	reader := multipart.NewReader(message.Body, params["boundary"])
	var parts []string
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(part)
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, part.Header.Get("Content-Type")+"|"+part.FileName()+"|"+string(content))
	}
	want := []string{"text/cloud-config||packages: [curl]\n", "text/x-shellscript|setup.sh|#!/bin/sh\ntrue\n"}
	if strings.Join(parts, "#") != strings.Join(want, "#") {
		t.Errorf("parts = %q, want %q", parts, want)
	}
	if data, err := h.machine().Data().ReadFile(cloudInitDone); err != nil || string(data) != id {
		t.Errorf("sentinel = %q, %v", data, err)
	}

	// The first boot only: the seed is taken away on the next one.
	h.reconfigure(cloud)
	h.up()
	if h.seed() != "" || fileExists(seed) {
		t.Errorf("the seed is still there: %q", h.devices())
	}
	if !strings.Contains(h.ui.Text(), "cloud_init_first_boot_only") {
		t.Error("nothing says that cloud_init was not set up again")
	}
}

func TestCloudInitOnEveryBoot(t *testing.T) {
	body := cloud + "\n  config.vm.cloud_init_first_boot_only = false"
	h := cloudUp(t, body)
	seed := h.seed()

	h.reconfigure(body)
	h.up()
	if h.seed() != seed || len(h.mediaChanges()) != 0 {
		t.Errorf("the same seed was changed: %q", h.mediaChanges())
	}

	h.reconfigure(strings.Replace(body, "curl", "git", 1))
	h.up()
	if h.seed() == seed || h.seed() == "" || fileExists(seed) {
		t.Errorf("seed = %q, before %q", h.seed(), seed)
	}
}

type answers struct {
	core.Communicator
	status []int
	lines  []string
}

func (a *answers) Execute(_ context.Context, c core.GuestCommand) (int, error) {
	line := c.Line
	if c.Sudo {
		line = "sudo " + line
	}
	a.lines = append(a.lines, line)
	return a.status[len(a.lines)-1], nil
}

func TestAwaitCloudInit(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status []int
		want   error
	}{
		{"done", []int{0, 0}, nil},
		{"not installed", []int{127}, ErrCloudInitNotFound},
		{"failed", []int{0, 1}, ErrCloudInitFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &answers{status: tt.status}
			err := awaitCloudInit(t.Context(), c, "default", &uitest.Recorder{})
			if !errors.Is(err, tt.want) || (tt.want == nil && err != nil) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			want := []string{"command -v cloud-init", "sudo cloud-init status --wait"}[:len(tt.status)]
			if strings.Join(c.lines, ",") != strings.Join(want, ",") {
				t.Errorf("commands = %q", c.lines)
			}
		})
	}
}

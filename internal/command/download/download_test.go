package download

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	manager "github.com/NoobforAl/vgo/internal/download"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

const size = 64 << 10

type fixture struct {
	t    *testing.T
	home string
	p    platform.Platform
}

// tempDir is t.TempDir that waits out a virus scanner holding a deleted file,
// which makes the plain cleanup fail on Windows with "directory not empty".
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "vgo-download-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var err error
		for range 100 {
			if err = os.RemoveAll(dir); err == nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Error(err)
	})
	return dir
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	home := filepath.Join(tempDir(t), "home")
	env := map[string]string{"VGO_HOME": home}
	return &fixture{t: t, home: home, p: platform.Platform{
		OS:          "linux",
		LookupEnv:   func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		UserHomeDir: func() (string, error) { return home, nil },
	}}
}

func (f *fixture) run(args ...string) (*uitest.Recorder, int, error) {
	f.t.Helper()
	u := &uitest.Recorder{}
	status, err := Command().Run(context.Background(), &cli.Invocation{
		Args: args, UI: u, Platform: f.p, Scrubber: &secrets.Scrubber{},
	})
	return u, status, err
}

func (f *fixture) ok(args ...string) *uitest.Recorder {
	f.t.Helper()
	u, status, err := f.run(args...)
	if err != nil || status != 0 {
		f.t.Fatalf("%v: status %d, %v", args, status, err)
	}
	return u
}

// partial downloads address and cancels it half way.
func (f *fixture) partial(address string, sent <-chan struct{}) {
	f.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	home, err := state.NewHome(f.p)
	if err != nil {
		f.t.Fatal(err)
	}
	dir, err := home.Ensure("tmp")
	if err != nil {
		f.t.Fatal(err)
	}
	m := manager.New(manager.Options{Dir: dir})
	go func() {
		<-sent
		for {
			list, err := m.List()
			if err == nil && len(list) > 0 && list[0].Done == size/2 {
				cancel()
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	if _, err := m.Fetch(ctx, manager.Request{URL: address}); !errors.Is(err, context.Canceled) {
		f.t.Fatalf("Fetch = %v", err)
	}
}

// halfServer sends half of the file the first time and then stalls.
func halfServer(t *testing.T) (*httptest.Server, <-chan struct{}) {
	t.Helper()
	body := []byte(strings.Repeat("x", size))
	sent, release := make(chan struct{}), make(chan struct{})
	first := make(chan struct{}, 1)
	first <- struct{}{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", "bytes "+strconv.Itoa(size/2)+"-"+strconv.Itoa(size-1)+"/"+strconv.Itoa(size))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body[size/2:])
			return
		}
		select {
		case <-first:
			w.Header().Set("Content-Length", strconv.Itoa(size))
			_, _ = w.Write(body[:size/2])
			_ = http.NewResponseController(w).Flush()
			close(sent)
			<-release
		default:
			_, _ = w.Write(body)
		}
	}))
	t.Cleanup(s.Close)
	t.Cleanup(func() { close(release) })
	return s, sent
}

func TestNothingIsCreated(t *testing.T) {
	f := newFixture(t)
	if got := f.ok("list").Text("info"); !strings.Contains(got, "no unfinished downloads") {
		t.Errorf("list said %q", got)
	}
	if got := f.ok("clean").Text("info"); !strings.Contains(got, "nothing to clean") {
		t.Errorf("clean said %q", got)
	}
	if _, _, err := f.run("resume"); !errors.Is(err, manager.ErrNotFound) {
		t.Errorf("resume = %v", err)
	}
	if _, err := os.Stat(f.home); !errors.Is(err, os.ErrNotExist) {
		t.Error("the home was created")
	}
}

func TestListResumeClean(t *testing.T) {
	f := newFixture(t)
	s, sent := halfServer(t)
	f.partial(s.URL+"/a.box", sent)

	u := f.ok("list")
	out := u.Text("output")
	for _, want := range []string{"0.0 MiB of 0.1 MiB (50%)", s.URL + "/a.box"} {
		if !strings.Contains(out, want) {
			t.Errorf("list lacks %q:\n%s", want, out)
		}
	}
	if got := u.Text("machine"); !strings.HasPrefix(got, "download,") || !strings.Contains(got, ",32768,65536,") {
		t.Errorf("machine record %q", got)
	}

	got := f.ok("resume").Text("success")
	if !strings.Contains(got, "Downloaded") {
		t.Errorf("resume said %q", got)
	}
	if list := f.ok("list").Text("info"); !strings.Contains(list, "no unfinished downloads") {
		t.Errorf("list said %q", list)
	}
	if got := f.ok("clean").Text("success"); !strings.Contains(got, "Removed 1 download(s), 0.1 MiB") {
		t.Errorf("clean said %q", got)
	}
}

func TestForeignHomeIsRefused(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(filepath.Join(f.home, "tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"list", "resume", "clean"} {
		if _, _, err := f.run(sub); apperr.Class(err) != "Vagrant::Errors::HomeDirectoryNotAccessible" {
			t.Errorf("%s = %v", sub, err)
		}
	}
}

func TestBadArguments(t *testing.T) {
	f := newFixture(t)
	for _, args := range [][]string{nil, {"other"}, {"list", "x"}, {"resume", "a", "b"}, {"clean", "x"}} {
		if _, _, err := f.run(args...); !errors.Is(err, cli.ErrInvalidOptions) {
			t.Errorf("%v = %v", args, err)
		}
	}
	if u := f.ok("--help"); !strings.Contains(u.Text("output"), "resume [id]") {
		t.Errorf("help: %q", u.Text("output"))
	}
}

package upload

import (
	"archive/tar"
	archivezip "archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

type fixture struct {
	h    *harness.Harness
	comm *remote.Communicator
}

func booted(t *testing.T, vagrantfile string) *fixture {
	t.Helper()
	f := &fixture{h: harness.New(t, vagrantfile), comm: &remote.Communicator{}}
	f.comm.Answer = func(c core.GuestCommand) remote.Reply {
		if strings.HasPrefix(c.Line, "mktemp") {
			return remote.Reply{Stdout: "/tmp/vagrant-upload-abc\n"}
		}
		return remote.Reply{}
	}
	f.h.OK(up.Command(f.h.Registry))
	f.h.Write("data/a", "alpha")
	f.h.Write("data/sub/b", "beta")
	return f
}

func (f *fixture) run(args ...string) error {
	// The source of a command line is relative to the working directory, which
	// the tests leave alone.
	for i, a := range args {
		if a == "data" || a == "data/a" {
			args[i] = filepath.Join(f.h.Root, a)
		}
	}
	_, err := f.h.Run(Command(f.h.Registry, remote.Connect(f.comm), remote.Detect(&remote.Guest{})), args...)
	return err
}

func TestUpload(t *testing.T) {
	for _, tt := range []struct {
		args     []string
		to       string
		contents bool
	}{
		{[]string{"data/a"}, "a", false},
		{[]string{"data/a", "/tmp/x"}, "/tmp/x", false},
		// A created machine as the second argument is the machine.
		{[]string{"data/a", "default"}, "a", false},
		{[]string{"data/a", "there", "default"}, "there", false},
		{[]string{"data", "/srv/d"}, "/srv/d", true},
		{[]string{"-t", "data/a"}, "/tmp/vagrant-upload-abc/a", false},
		{[]string{"--temporary", "data"}, "/tmp/vagrant-upload-abc", true},
	} {
		f := booted(t, harness.Single)
		asked := strings.Join(tt.args, " ")
		if err := f.run(tt.args...); err != nil {
			t.Fatalf("%s: %v", asked, err)
		}
		uploads := f.comm.Uploads()
		if len(uploads) != 1 || uploads[0].To != tt.to || strings.HasSuffix(uploads[0].From, "/.") != tt.contents {
			t.Errorf("%s: %+v", asked, uploads)
		}
		f.h.Expect("Upload has completed successfully!", "Destination: "+tt.to)
	}
}

func unpacked(t *testing.T, kind string, data []byte) map[string]string {
	t.Helper()
	out := map[string]string{}
	if kind == "zip" {
		r, err := archivezip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range r.File {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(rc)
			if err != nil {
				t.Fatal(err)
			}
			out[f.Name] = string(body)
		}
		return out
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for r := tar.NewReader(gz); ; {
		header, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		out[header.Name] = string(body)
	}
}

func TestUploadCompressed(t *testing.T) {
	all := map[string]string{"a": "alpha", "sub/": "", "sub/b": "beta"}
	for _, tt := range []struct {
		args   []string
		kind   string
		holds  map[string]string
		unpack string
	}{
		{[]string{"-c", "data", "/srv/it's"}, "tgz", all,
			`mkdir -p -- '/srv/it'\''s' && tar -C '/srv/it'\''s' -xzf '/tmp/vagrant-upload-abc/upload.tgz'`},
		{[]string{"-C", "zip", "data", "~/d"}, "zip", all,
			`mkdir -p -- "$HOME"/'d' && unzip -q -o '/tmp/vagrant-upload-abc/upload.zip' -d "$HOME"/'d'`},
		{[]string{"--compression-type=tgz", "data/a", "/srv/"}, "tgz", map[string]string{"a": "alpha"},
			`mkdir -- '/tmp/vagrant-upload-abc/content' && tar -C '/tmp/vagrant-upload-abc/content' -xzf ` +
				`'/tmp/vagrant-upload-abc/upload.tgz' && mkdir -p -- "$(dirname -- '/srv/a')" && ` +
				`mv -f -- '/tmp/vagrant-upload-abc/content/a' '/srv/a'`},
	} {
		f := booted(t, harness.Single)
		if err := f.run(tt.args...); err != nil {
			t.Fatal(err)
		}
		uploads := f.comm.Uploads()
		if len(uploads) != 1 || uploads[0].To != "/tmp/vagrant-upload-abc/upload."+tt.kind {
			t.Fatalf("%+v", uploads)
		}
		if got := unpacked(t, tt.kind, uploads[0].Content); !maps.Equal(got, tt.holds) {
			t.Errorf("the archive holds %v", got)
		}
		events := f.comm.Events()
		if !slices.Contains(events, "exec "+tt.unpack) {
			t.Errorf("events:\n%q\nwant\n%q", events, tt.unpack)
		}
		if !slices.Contains(events, "exec rm -rf -- '/tmp/vagrant-upload-abc'") {
			t.Errorf("the archive stays in the guest: %q", events)
		}
	}
}

func TestUploadRefuses(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want error
	}{
		{nil, errUsage},
		{[]string{"1", "2", "3", "4"}, errUsage},
		{[]string{"missing"}, errSourceMissing},
		{[]string{"-C", "rar", "data"}, errCompressionType},
		{[]string{"-t", "data", "/x"}, errTemporaryDestination},
		{[]string{"data", "/x", "nobody"}, core.ErrMachineNotFound},
	} {
		f := booted(t, harness.Single)
		if err := f.run(tt.args...); !errors.Is(err, tt.want) {
			t.Errorf("%v: %v, want %v", tt.args, err, tt.want)
		}
		if len(f.comm.Uploads()) != 0 {
			t.Errorf("%v: something was uploaded", tt.args)
		}
	}
	h := harness.New(t, harness.Single)
	f := &fixture{h: h, comm: &remote.Communicator{}}
	h.Write("data/a", "x")
	if err := f.run("data/a"); !errors.Is(err, project.ErrVMNotCreated) {
		t.Errorf("no machine: %v", err)
	}
}

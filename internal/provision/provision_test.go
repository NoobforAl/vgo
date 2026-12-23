package provision

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/download"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

func vagrantfile(lines ...string) string {
	return "Vagrant.configure(\"2\") do |config|\n  config.vm.box = \"b\"\n  " +
		strings.Join(lines, "\n  ") + "\nend\n"
}

type fetcher struct {
	body  string
	asked []string
}

func (f *fetcher) Get(_ context.Context, r download.Request, _ int64) ([]byte, http.Header, string, error) {
	f.asked = append(f.asked, r.URL)
	return []byte(f.body), nil, r.URL, nil
}

type fixture struct {
	h     *harness.Harness
	m     *core.Machine
	said  *uitest.Recorder
	comm  *remote.Communicator
	guest *remote.Guest
	run   core.Provisioning
}

func setup(t *testing.T, o Options, lines ...string) *fixture {
	t.Helper()
	h := harness.New(t, vagrantfile(lines...))
	m, said := remote.Machine(t, h, "fake")
	o.Platform = h.Platform()
	o.Scrubber = h.Scrubber
	return &fixture{h: h, m: m, said: said, comm: &remote.Communicator{}, guest: &remote.Guest{}, run: New(o)}
}

func (f *fixture) provision(req core.ProvisionRequest) error {
	return f.run.Run(context.Background(), core.ProvisionTarget{
		Machine: f.m, Communicator: f.comm, Guest: f.guest,
		AfterReboot: func(context.Context) error { f.comm.Note("after reboot"); return nil },
	}, req)
}

// ran lists the provisioners that a run announced since the mark.
func (f *fixture) ran(mark int) []string {
	var out []string
	for _, m := range f.said.Messages()[mark:] {
		if name, ok := strings.CutPrefix(m.Text, "Running provisioner: "); ok {
			out = append(out, strings.TrimSuffix(strings.TrimSuffix(name, "..."), " (shell)"))
		}
	}
	return out
}

func TestOrder(t *testing.T) {
	f := setup(t, Options{},
		`config.vm.provision "a", type: "shell", inline: "true"`,
		`config.vm.provision "b", type: "shell", inline: "true"`,
		`config.vm.provision "before-b", type: "shell", inline: "true", before: "b"`,
		`config.vm.provision "after-a-1", type: "shell", inline: "true", after: "a"`,
		`config.vm.provision "after-a-2", type: "shell", inline: "true", after: "a"`,
		`config.vm.provision "first", type: "shell", inline: "true", before: :all`,
		`config.vm.provision "second", type: "shell", inline: "true", before: :all`,
		`config.vm.provision "each-1", type: "shell", inline: "true", before: :each`,
		`config.vm.provision "each-2", type: "shell", inline: "true", before: :each`,
		`config.vm.provision "trail", type: "shell", inline: "true", after: :each`,
		`config.vm.provision "last-1", type: "shell", inline: "true", after: :all`,
		`config.vm.provision "last-2", type: "shell", inline: "true", after: :all`)
	plan, err := order(f.m.Config().VM.Provisioners)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range plan {
		got = append(got, nameOf(p))
	}
	// Vagrant's order, with its turning round of "each" and of "after all".
	want := []string{"first", "second"}
	for _, name := range []string{"a", "after-a-2", "after-a-1", "before-b", "b"} {
		want = append(want, "each-2", "each-1", name, "trail")
	}
	want = append(want, "last-2", "last-1")
	if !slices.Equal(got, want) {
		t.Errorf("order:\n%v\nwant\n%v", got, want)
	}

	if _, err := order([]*config.Provisioner{{
		Name: "x", Before: config.Value[config.Anchor]{State: config.Set, V: config.Anchor{Name: "gone"}},
	}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a target that is not there: %v", err)
	}
}

func TestRunOnce(t *testing.T) {
	f := setup(t, Options{},
		`config.vm.provision "once", type: "shell", inline: "true"`,
		`config.vm.provision "always", type: "shell", inline: "true", run: "always"`,
		`config.vm.provision "never", type: "shell", inline: "true", run: "never"`,
		`config.vm.provision "shell", name: "by-option", inline: "true"`)
	if err := f.m.SetID(context.Background(), "one"); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name string
		req  core.ProvisionRequest
		want []string
	}{
		{"a new machine", core.ProvisionRequest{}, []string{"once", "always", "by-option"}},
		{"again", core.ProvisionRequest{}, []string{"always"}},
		{"--provision", core.ProvisionRequest{Mode: core.ProvisionForced}, []string{"once", "always", "by-option"}},
		{"a name", core.ProvisionRequest{Only: []string{"by-option"}}, []string{"by-option"}},
		{"a never one", core.ProvisionRequest{Only: []string{"never"}}, []string{"never"}},
		{"the type", core.ProvisionRequest{Only: []string{"shell"}}, []string{"once", "always", "by-option"}},
		{"another type", core.ProvisionRequest{Only: []string{"file"}}, nil},
		{"--no-provision", core.ProvisionRequest{Mode: core.ProvisionDisabled}, nil},
	} {
		mark := len(f.said.Messages())
		if err := f.provision(step.req); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got := f.ran(mark); !slices.Equal(got, step.want) {
			t.Errorf("%s ran %v, want %v", step.name, got, step.want)
		}
		said := f.said.Messages()[mark:]
		told := slices.ContainsFunc(said, func(m uitest.Message) bool { return m.Text == disabledBySentinel })
		if told != (step.name == "again") {
			t.Errorf("%s: said the machine is provisioned: %v", step.name, told)
		}
	}
	if data, err := f.m.Data().ReadFile(sentinelFile); err != nil || string(data) != "1.5:one" {
		t.Errorf("sentinel %q, %v", data, err)
	}

	// Another machine under the same name starts again.
	if err := f.m.Data().WriteFile(sentinelFile, []byte("1.5:other")); err != nil {
		t.Fatal(err)
	}
	mark := len(f.said.Messages())
	if err := f.provision(core.ProvisionRequest{}); err != nil {
		t.Fatal(err)
	}
	if got := f.ran(mark); len(got) != 3 {
		t.Errorf("a new machine ran %v", got)
	}
}

func TestDisabledLeavesNoSentinel(t *testing.T) {
	f := setup(t, Options{}, `config.vm.provision "shell", inline: "true"`)
	if err := f.provision(core.ProvisionRequest{Mode: core.ProvisionDisabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.Data().ReadFile(sentinelFile); err == nil {
		t.Error("the machine counts as provisioned")
	}
	if len(f.comm.Events()) != 0 {
		t.Errorf("events: %v", f.comm.Events())
	}
}

// The provider gives no guest when it has none and nothing has to run.
func TestNoProvisionersNeedNoGuest(t *testing.T) {
	f := setup(t, Options{})
	err := f.run.Run(context.Background(), core.ProvisionTarget{Machine: f.m, Communicator: f.comm},
		core.ProvisionRequest{Mode: core.ProvisionForced})
	if err != nil || len(f.comm.Events()) != 0 {
		t.Errorf("%v %v", err, f.comm.Events())
	}
}

func TestShell(t *testing.T) {
	f := setup(t, Options{},
		`config.vm.provision "shell", inline: "echo a\r\necho b\r\n", args: ["it's", "a b"], env: {"K" => "v w"}`)
	f.comm.Answer = func(c core.GuestCommand) remote.Reply {
		if strings.HasPrefix(c.Line, "chmod") {
			return remote.Reply{Stdout: "one\ntw", Stderr: "bad\n"}
		}
		return remote.Reply{}
	}
	if err := f.provision(core.ProvisionRequest{}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"sudo rm -f -- '/tmp/vagrant-shell'",
		"upload /tmp/vagrant-shell",
		`sudo chmod +x '/tmp/vagrant-shell' && K='v w' '/tmp/vagrant-shell' 'it'\''s' 'a b'`,
	}
	if got := f.comm.Events(); !slices.Equal(got, want) {
		t.Errorf("events:\n%q\nwant\n%q", got, want)
	}
	if got := string(f.comm.Uploads()[0].Content); got != "echo a\necho b\n" {
		t.Errorf("the script: %q", got)
	}
	if _, err := os.Stat(f.comm.Uploads()[0].From); err == nil {
		t.Error("the copy of the script was left behind")
	}
	if got := f.said.Text("detail"); got != "Running: inline script\nbad\none\ntw" && got != "Running: inline script\none\nbad\ntw" {
		t.Errorf("detail: %q", got)
	}
}

// The command line must give the script exactly the configured values.
func TestShellQuoting(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("there is no sh to ask")
	}
	dir := t.TempDir()
	script := filepath.ToSlash(filepath.Join(dir, "a b'; touch pwned0; '.sh"))
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s\\0' \"$K\" \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	hostile := []string{`'; touch pwned1; '`, `$(touch pwned2)`, "`touch pwned3`", `" && touch pwned4`, "a\nb", "", "*"}
	line := commandLine(&config.Shell{
		Env:  config.Value[[]config.EnvVar]{V: []config.EnvVar{{Name: "K", Value: hostile[0] + hostile[1]}}},
		Args: config.Value[config.ShellArgs]{V: config.ShellArgs{List: true, Values: hostile}},
	}, script)
	cmd := exec.Command(sh, "-c", line)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	got := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if want := append([]string{hostile[0] + hostile[1]}, hostile...); !slices.Equal(got, want) {
		t.Errorf("the script got %q, want %q", got, want)
	}
	if found, err := filepath.Glob(filepath.Join(dir, "pwned*")); err != nil || len(found) != 0 {
		t.Errorf("a value was run: %v %v", found, err)
	}

	one := commandLine(&config.Shell{
		Args: config.Value[config.ShellArgs]{V: config.ShellArgs{Values: []string{"--a 'b c'"}}},
	}, "/x")
	if one != "chmod +x '/x' && '/x' --a 'b c'" {
		t.Errorf("one string is shell text: %s", one)
	}
}

func TestShellSettings(t *testing.T) {
	f := setup(t, Options{},
		`config.vm.provision "shell", inline: "x\r\n", binary: true, privileged: false, upload_path: "run.sh", name: "n", sensitive: true, env: {"P" => "hunter2"}`)
	if err := f.provision(core.ProvisionRequest{}); err != nil {
		t.Fatal(err)
	}
	events := f.comm.Events()
	if last := events[len(events)-1]; last != "exec chmod +x './run.sh' && P='hunter2' './run.sh'" {
		t.Errorf("command: %q", last)
	}
	if got := string(f.comm.Uploads()[0].Content); got != "x\r\n" {
		t.Errorf("a binary script was changed: %q", got)
	}
	if !strings.Contains(f.said.Text("detail"), "Running: script: n") {
		t.Errorf("detail: %q", f.said.Text("detail"))
	}
	if got := f.h.Scrubber.Scrub("password hunter2"); strings.Contains(got, "hunter2") {
		t.Errorf("a sensitive value is not scrubbed: %q", got)
	}
}

func TestShellFromURL(t *testing.T) {
	body := "#!/bin/sh\r\n"
	sum := sha256.Sum256([]byte(body))
	for checksum, want := range map[string]error{hex.EncodeToString(sum[:]): nil, "00": download.ErrChecksum} {
		fetch := &fetcher{body: body}
		f := setup(t, Options{Fetcher: fetch},
			`config.vm.provision "shell", path: "https://example.test/s.sh", sha256: "`+checksum+`"`)
		err := f.provision(core.ProvisionRequest{})
		if !errors.Is(err, want) || (want == nil) != (err == nil) {
			t.Fatalf("%s: %v", checksum, err)
		}
		if !slices.Equal(fetch.asked, []string{"https://example.test/s.sh"}) {
			t.Errorf("asked %v", fetch.asked)
		}
		if uploads := f.comm.Uploads(); (want == nil) != (len(uploads) == 1) {
			t.Errorf("%s: uploads %v", checksum, uploads)
		}
	}
}

func TestShellPathAndFailure(t *testing.T) {
	f := setup(t, Options{},
		`config.vm.provision "a", type: "shell", path: "scripts/a.sh"`,
		`config.vm.provision "b", type: "shell", inline: "true"`)
	f.h.Write("scripts/a.sh", "echo from a file\n")
	f.comm.Answer = func(c core.GuestCommand) remote.Reply {
		if strings.HasPrefix(c.Line, "chmod") {
			return remote.Reply{Status: 3}
		}
		return remote.Reply{}
	}
	mark := len(f.said.Messages())
	if err := f.provision(core.ProvisionRequest{}); !errors.Is(err, ErrBadExit) {
		t.Fatalf("a failed script: %v", err)
	}
	if got := f.ran(mark); !slices.Equal(got, []string{"a"}) {
		t.Errorf("ran %v after a failure", got)
	}
	if got := string(f.comm.Uploads()[0].Content); got != "echo from a file\n" {
		t.Errorf("the script: %q", got)
	}
}

func TestReboot(t *testing.T) {
	f := setup(t, Options{}, `config.vm.provision "shell", inline: "true", reboot: true`)
	f.comm.Answer = func(c core.GuestCommand) remote.Reply {
		if strings.HasPrefix(c.Line, "chmod") {
			return remote.Reply{Status: 1}
		}
		return remote.Reply{}
	}
	// As in Vagrant the machine restarts although the script failed.
	if err := f.provision(core.ProvisionRequest{}); !errors.Is(err, ErrBadExit) {
		t.Fatal(err)
	}
	events := f.comm.Events()
	if got, want := events[len(events)-4:], []string{"reboot", "close", "wait", "after reboot"}; !slices.Equal(got, want) {
		t.Errorf("events %q", events)
	}

	err := f.run.Run(context.Background(), core.ProvisionTarget{
		Machine: f.m, Communicator: f.comm, Guest: remote.BareGuest{},
	}, core.ProvisionRequest{Mode: core.ProvisionForced})
	if !errors.Is(err, ErrGuest) || len(f.comm.Events()) != len(events) {
		t.Errorf("a guest that cannot reboot: %v", err)
	}
}

func TestOnlyRebootOrReset(t *testing.T) {
	f := setup(t, Options{},
		`config.vm.provision "shell", reset: true`,
		`config.vm.provision "shell", reboot: true`)
	f.comm.WaitErr = errors.New("gone")
	if err := f.provision(core.ProvisionRequest{}); !errors.Is(err, f.comm.WaitErr) {
		t.Fatal(err)
	}
	if got, want := f.comm.Events(), []string{"close", "reboot", "close", "wait"}; !slices.Equal(got, want) {
		t.Errorf("events %q", got)
	}
}

func TestCheck(t *testing.T) {
	for _, tt := range []struct {
		line string
		req  core.ProvisionRequest
		want error
	}{
		{line: `config.vm.provision "shell", inline: "true"`},
		{line: `config.vm.provision "chef_solo"`},
		{line: `config.vm.communicator = "winrm"; config.vm.provision "chef_solo"`, want: ErrUnsupported},
		{line: `config.vm.communicator = "winrm"; config.vm.provision "salt"`, req: core.ProvisionRequest{Mode: core.ProvisionDisabled}},
		{line: `config.vm.communicator = "winrm"; config.vm.provision "salt"`, req: core.ProvisionRequest{Only: []string{"shell"}}},
		{line: `config.vm.communicator = "winrm"; config.vm.provision "salt", run: "never"`},
		{line: `config.vm.provision "shell", inline: "true", env: {"A;rm -rf /" => "x"}`, want: ErrInvalid},
		{line: `config.vm.provision "shell", inline: "true", upload_path: "~/x"`, want: ErrInvalid},
		{line: `config.vm.provision "shell", inline: "true", upload_path: "/tmp/"`, want: ErrInvalid},
		{line: `config.vm.provision "shell", inline: "true", powershell_args: "-NoProfile"`, want: ErrUnsupported},
		{line: `config.vm.provision "shell", inline: "true", powershell_elevated_interactive: true`, want: ErrUnsupported},
		{line: `config.vm.provision "shell", inline: "true", md5: "00"`, want: ErrUnsupported},
		{line: `config.vm.provision "shell", path: "ftp://example.test/s"`, want: ErrUnsupported},
		{line: `config.vm.provision "file", source: ".", destination: "~bob/x"`, want: ErrUnsupported},
	} {
		f := setup(t, Options{}, tt.line)
		err := f.run.Check(t.Context(), f.m, tt.req)
		if !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) {
			t.Errorf("%s %+v: %v, want %v", tt.line, tt.req, err, tt.want)
		}
	}
}

func TestFile(t *testing.T) {
	sep := string(filepath.Separator)
	for _, tt := range []struct {
		source, destination string
		contents            bool // of the directory
	}{
		{"dir", "/to", true},
		{"dir", "/to/", false},
		{"dir/.", "/to/", true},
		{".", "/to/", true},
		{"dir/f", "/to/", false},
	} {
		f := setup(t, Options{},
			`config.vm.provision "file", source: "`+tt.source+`", destination: "`+tt.destination+`"`)
		f.h.Write("dir/f", "x")
		if err := f.provision(core.ProvisionRequest{}); err != nil {
			t.Fatal(err)
		}
		got := f.comm.Uploads()[0]
		if got.To != tt.destination || strings.HasSuffix(got.From, sep+".") != tt.contents ||
			!strings.HasPrefix(got.From, f.h.Root) {
			t.Errorf("%s to %s: %+v", tt.source, tt.destination, got)
		}
		if !strings.Contains(f.said.Text("detail"), tt.source+" => "+tt.destination) {
			t.Errorf("detail %q", f.said.Text("detail"))
		}
	}
}

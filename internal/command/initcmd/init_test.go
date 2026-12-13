package initcmd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	store "github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/box"
	"github.com/NoobforAl/vgo/internal/command/validate"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/process/processtest"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// valid runs "vgo validate" on the project and returns what was loaded.
func valid(t *testing.T, h *harness.Harness) *load.Result {
	t.Helper()
	h.OK(validate.Command())
	h.Expect("Vagrantfile validated successfully.")
	loaded, err := load.Load(h.Platform(), config.PluginTypes{})
	if err != nil {
		t.Fatal(err)
	}
	return loaded
}

func TestWritesAFileThatValidates(t *testing.T) {
	for _, args := range [][]string{nil, {"-m"}} {
		h := harness.New(t, "")
		h.NoTTY = true
		h.OK(Command(), args...)
		h.Expect("A `Vagrantfile.hcl` has been placed in this directory.", "`vgo up`")
		loaded := valid(t, h)
		if got := loaded.Env.Machines[0].Config.VM.Box.V; got != "base" {
			t.Errorf("box %q", got)
		}
		if filepath.Base(loaded.ProjectFile) != "Vagrantfile.hcl" || len(loaded.Warnings) != 0 {
			t.Errorf("%s: %v", loaded.ProjectFile, loaded.Warnings)
		}
	}
}

func TestExamplesValidateWhenUncommented(t *testing.T) {
	h := harness.New(t, "")
	h.NoTTY = true
	text, err := render("full", fullTemplate, values{BoxName: "a/b", CPUs: 1, Memory: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(text, exampleMark) == 0 {
		t.Fatal("no examples")
	}
	h.Write("Vagrantfile.hcl", strings.ReplaceAll(text, exampleMark, ""))
	vm := valid(t, h).Env.Machines[0].Config.VM
	if vm.Hostname.V != "web" || len(vm.Networks) == 0 || len(vm.VirtualBox.Customizations) == 0 {
		t.Errorf("the examples were not read: %+v", vm)
	}

	h.OK(Command(), "--output", "written.hcl")
	if got := read(t, filepath.Join(h.Root, "written.hcl")); strings.Contains(got, exampleMark) {
		t.Errorf("a marker is left:\n%s", got)
	}
}

func TestValuesAreTakenLiterally(t *testing.T) {
	// A URL can hold anything, so it shows that the strings are escaped.
	for _, url := range []string{
		"https://example.com/a.box", `quote"and\slash\n`, "${var}", "%{if}", "a$${b", "%%{", "$$$", "100%", "ünï",
	} {
		h := harness.New(t, "")
		h.NoTTY = true
		h.OK(Command(), "--box-version", ">= 1.0, < 2", "generic/alpine319", url)
		vm := valid(t, h).Env.Machines[0].Config.VM
		if vm.Box.V != "generic/alpine319" || !slices.Equal(vm.BoxURL.V, []string{url}) {
			t.Errorf("%q: box %q url %q", url, vm.Box.V, vm.BoxURL.V)
		}
		if !strings.Contains(vm.BoxVersion.V, "< 2") {
			t.Errorf("%q: version %q", url, vm.BoxVersion.V)
		}
	}
}

func TestBadInput(t *testing.T) {
	h := harness.New(t, "")
	h.NoTTY = true
	for _, args := range [][]string{
		{""}, {"a\nb"}, {"a", "b", "c"}, {"--box-version", "newest"}, {"--output", ""},
	} {
		if code, err := h.Run(Command(), args...); code != 1 || err == nil {
			t.Errorf("%q: exit %d, %v", args, code, err)
		}
	}
	if _, err := h.Run(Command(), "a", "b", "c"); !errors.Is(err, cli.ErrInvalidOptions) {
		t.Errorf("got %v", err)
	}
	if _, err := h.Run(Command(), `quote"and\slash`); !errors.Is(err, store.ErrInvalidName) {
		t.Errorf("a name no box can have: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.Root, "Vagrantfile.hcl")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a file was written: %v", err)
	}
}

func TestExistingFiles(t *testing.T) {
	h := harness.New(t, "")
	h.NoTTY = true
	h.Write("Vagrantfile.hcl", "mine")
	if _, err := h.Run(Command()); !errors.Is(err, errExists) {
		t.Errorf("got %v", err)
	}
	if got := read(t, filepath.Join(h.Root, "Vagrantfile.hcl")); got != "mine" {
		t.Errorf("overwritten: %q", got)
	}
	h.OK(Command(), "-f")
	valid(t, h)

	// A Ruby Vagrantfile would be shadowed by the new file.
	h = harness.New(t, harness.Single)
	h.NoTTY = true
	if _, err := h.Run(Command()); !errors.Is(err, errExists) || !strings.Contains(err.Error(), "`Vagrantfile`") {
		t.Errorf("got %v", err)
	}
	h.OK(Command(), "--force")
	h.Expect("Vagrantfile is still there. vgo reads Vagrantfile.hcl and ignores it.")

	h = harness.New(t, harness.Single)
	h.NoTTY = true
	h.OK(Command(), "--output", "other.hcl")
}

func TestOutputToStdout(t *testing.T) {
	h := harness.New(t, "")
	h.Free = 0
	h.OK(Command(), "--output", "-", "-m", "x")
	got := h.UI.Text()
	if !strings.HasPrefix(got, "vm {\n  box = \"x\"\n\n  # The size") || !strings.Contains(got, "memory = 1024") {
		t.Errorf("got %q", got)
	}
	if len(h.Questions()) != 0 {
		t.Errorf("asked %q", h.Questions())
	}
	entries, err := os.ReadDir(h.Root)
	if err != nil || len(entries) != 0 {
		t.Errorf("files were made: %v %v", entries, err)
	}
}

func TestTemplate(t *testing.T) {
	h := harness.New(t, "")
	h.NoTTY = true
	h.Write("t.tmpl", "vm {\n  box = {{quote .BoxName}}\n  hostname = \"from-template\"\n}\n")
	h.OK(Command(), "--template", "t.tmpl", "my/box")
	if vm := valid(t, h).Env.Machines[0].Config.VM; vm.Box.V != "my/box" || vm.Hostname.V != "from-template" {
		t.Errorf("%q %q", vm.Box.V, vm.Hostname.V)
	}

	h.Write("old.erb", "x")
	h.Write("erb.tmpl", `config.vm.box = "<%= box_name %>"`)
	h.Write("bad.tmpl", "{{.Nothing}}")
	for name, want := range map[string]error{
		"old.erb": errRubyTemplate, "erb.tmpl": errRubyTemplate, "absent": errTemplateNotFound, "bad.tmpl": nil,
	} {
		_, err := h.Run(Command(), "-f", "--template", name)
		if err == nil || (want != nil && !errors.Is(err, want)) {
			t.Errorf("%s: %v", name, err)
		}
	}
	h.Env["VAGRANT_DEFAULT_TEMPLATE"] = "old.erb"
	if _, err := h.Run(Command(), "-f"); !errors.Is(err, errRubyTemplate) {
		t.Errorf("VAGRANT_DEFAULT_TEMPLATE: %v", err)
	}
}

// addBox installs a box with one virtual disk of the given size in GiB.
func addBox(t *testing.T, h *harness.Harness, name, capacity, units string) {
	t.Helper()
	addDescribedBox(t, h, name,
		`<DiskSection><Disk ovf:capacity="`+capacity+`"`+units+` ovf:diskId="d"/></DiskSection>`)
}

// addDescribedBox installs a box whose OVF file holds the sections.
func addDescribedBox(t *testing.T, h *harness.Harness, name, sections string) {
	t.Helper()
	ovf := `<?xml version="1.0"?><Envelope xmlns:ovf="http://schemas.dmtf.org/ovf/envelope/1">` +
		sections + `</Envelope>`
	var buf bytes.Buffer
	zip := gzip.NewWriter(&buf)
	archive := tar.NewWriter(zip)
	for file, data := range map[string]string{"metadata.json": `{"provider":"virtualbox"}`, "box.ovf": ovf} {
		if err := archive.WriteHeader(&tar.Header{Name: file, Mode: 0o600, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(archive.Close(), zip.Close()); err != nil {
		t.Fatal(err)
	}
	path := h.Write("a.box", buf.String())
	free := h.Free
	h.Free = 1 << 50
	h.OK(box.Command(), "add", "--name", name, path)
	h.Free = free
}

func TestDiskSpace(t *testing.T) {
	for _, tt := range []struct {
		name            string
		capacity, units string
		answers         []string
		args            []string
		noTTY, written  bool
		asked           int
	}{
		{"cancel is the default", "137438953472", "", []string{""}, nil, false, false, 1},
		{"cancel", "137438953472", "", []string{"2"}, nil, false, false, 1},
		{"continue", "128", ` ovf:capacityAllocationUnits="byte * 2^30"`, []string{"1"}, nil, false, true, 1},
		{"no terminal", "137438953472", "", nil, nil, true, false, 0},
		{"ignored", "137438953472", "", nil, []string{"--ignore-disk-space"}, false, true, 0},
		{"enough", "1073741824", "", nil, nil, false, true, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := harness.New(t, "")
			addBox(t, h, "local/big", tt.capacity, tt.units)
			h.Free, h.Answers, h.NoTTY = 100<<30, tt.answers, tt.noTTY
			if !tt.noTTY {
				// Enter keeps the memory and the CPUs.
				h.Answers = append([]string{"", ""}, tt.answers...)
				tt.asked += 2
			}
			code, err := h.Run(Command(), append(tt.args, "local/big")...)
			_, statErr := os.Stat(filepath.Join(h.Root, "Vagrantfile.hcl"))
			if written := statErr == nil; written != tt.written {
				t.Errorf("written: %v, exit %d, %v", written, code, err)
			}
			if !tt.written && !errors.Is(err, store.ErrDiskSpace) {
				t.Errorf("got %v", err)
			}
			if got := len(h.Questions()); got != tt.asked {
				t.Errorf("asked %d times", got)
			}
			if tt.name != "enough" {
				h.Expect(`a machine of box "local/big" may need up to 128.0 GiB`, "has 100.0 GiB free")
			} else if strings.Contains(h.UI.Text(), "Warning") {
				t.Errorf("warned: %s", h.UI.Text())
			}
		})
	}
}

func TestNearlyFullAndUnknownBox(t *testing.T) {
	h := harness.New(t, "")
	h.Free, h.NoTTY = 1<<30, true
	h.OK(Command(), "not/installed")
	h.Expect("is nearly full: 1.0 GiB free")
	if len(h.Questions()) != 0 {
		t.Error("asked without knowing the size")
	}
}

func TestMachineFolderOfVirtualBox(t *testing.T) {
	h := harness.New(t, "")
	folder := filepath.Join(h.Root, "vms")
	h.Runner = &processtest.Fake{
		Paths: map[string]string{"VBoxManage": "vbox"},
		Responses: map[string]processtest.Response{
			"vbox list systemproperties": {Stdout: "Other: x\r\nDefault machine folder:          " + folder + "\r\n"},
		},
	}
	h.Free, h.NoTTY = 1<<30, true
	h.OK(Command())
	h.Expect("the drive of " + folder + " is nearly full")
}

// sizes returns what the written file gives the machine, and checks that both
// providers are given the same.
func sizes(t *testing.T, h *harness.Harness) (memory, cpus string) {
	t.Helper()
	vm := valid(t, h).Env.Machines[0].Config.VM
	for _, c := range vm.VirtualBox.Customizations {
		switch c.Command[2].Text {
		case "--memory":
			memory = c.Command[3].Text
		case "--cpus":
			cpus = c.Command[3].Text
		}
	}
	if got := strconv.Itoa(vm.HyperV.Memory.V) + " " + strconv.Itoa(vm.HyperV.CPUs.V); got != memory+" "+cpus {
		t.Errorf("hyperv has %s, virtualbox %s %s", got, memory, cpus)
	}
	return memory, cpus
}

func TestSize(t *testing.T) {
	hardware := func(cpus, memory int) string {
		item := func(kind, n int) string {
			return "<Item><ResourceType>" + strconv.Itoa(kind) + "</ResourceType><VirtualQuantity>" +
				strconv.Itoa(n) + "</VirtualQuantity></Item>"
		}
		return "<VirtualSystem><VirtualHardwareSection>" + item(3, cpus) + item(4, memory) +
			"</VirtualHardwareSection></VirtualSystem>"
	}
	for _, tt := range []struct {
		name         string
		box          string // the sections of an installed box, or none
		answers      []string
		args         []string
		noTTY        bool
		memory, cpus string
		asked        int
	}{
		{name: "no terminal", noTTY: true, memory: "1024", cpus: "1"},
		{name: "enter keeps", answers: []string{"", ""}, memory: "1024", cpus: "1", asked: 2},
		{name: "typed", answers: []string{"4096", "2"}, memory: "4096", cpus: "2", asked: 2},
		{name: "asked again", answers: []string{"much", "64", "512", "0", "3"}, memory: "512", cpus: "3", asked: 5},
		{name: "flags", args: []string{"--memory", "2048", "--cpus", "4"}, memory: "2048", cpus: "4"},
		{name: "one flag", args: []string{"--cpus", "4"}, answers: []string{""}, memory: "1024", cpus: "4", asked: 1},
		{name: "a bigger box", box: hardware(2, 2048), noTTY: true, memory: "2048", cpus: "2"},
		{name: "a smaller box", box: hardware(1, 256), noTTY: true, memory: "1024", cpus: "1"},
		{name: "flags win over the box", box: hardware(2, 2048), noTTY: true,
			args: []string{"--memory", "512", "--cpus", "1"}, memory: "512", cpus: "1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := harness.New(t, "")
			name := "not/installed"
			if tt.box != "" {
				name = "local/sized"
				addDescribedBox(t, h, name, tt.box)
			}
			h.Answers, h.NoTTY = tt.answers, tt.noTTY
			h.OK(Command(), append(tt.args, name)...)
			// Before sizes runs another command.
			if got := h.Questions(); len(got) != tt.asked {
				t.Errorf("asked %q", got)
			}
			if memory, cpus := sizes(t, h); memory != tt.memory || cpus != tt.cpus {
				t.Errorf("memory %s, cpus %s", memory, cpus)
			}
		})
	}
}

func TestSizeRefused(t *testing.T) {
	h := harness.New(t, "")
	h.Answers = []string{"a", "b", "c"}
	if _, err := h.Run(Command()); !errors.Is(err, errValue) {
		t.Errorf("three bad answers: %v", err)
	}
	h.NoTTY = true
	h.Write("plain.tmpl", "vm {\n  box = {{quote .BoxName}}\n}\n")
	for _, args := range [][]string{
		{"--memory", "0"}, {"--memory", "64"}, {"--cpus", "0"}, {"--cpus", "-1"},
		// The template would lose what the flag says.
		{"--template", "plain.tmpl", "--memory", "2048"},
		{"--template", "plain.tmpl", "--cpus", "2"},
	} {
		if _, err := h.Run(Command(), args...); !errors.Is(err, errValue) {
			t.Errorf("%q: %v", args, err)
		}
	}
	if _, err := os.Stat(filepath.Join(h.Root, "Vagrantfile.hcl")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a file was written: %v", err)
	}

	h.Write("sized.tmpl", "vm {\n  box = \"b\"\n  provider \"hyperv\" {\n    memory = {{.Memory}}\n  }\n}\n")
	h.OK(Command(), "--template", "sized.tmpl", "--memory", "2048")
	if got := valid(t, h).Env.Machines[0].Config.VM.HyperV.Memory.V; got != 2048 {
		t.Errorf("memory %d", got)
	}
}

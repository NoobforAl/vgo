package syncedfolder

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/pluginhost"
	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
	"github.com/NoobforAl/vgo/pkg/sdk"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/remote"
)

// unusable makes the plugin say that it cannot work with the machine.
const unusable = "VGO_TEST_UNUSABLE"

// The test binary is the plugin when vgo starts it as one.
func TestMain(m *testing.M) {
	if os.Getenv(pluginproto.CookieEnv) == pluginproto.Cookie {
		sdk.Serve(sdk.Plugin{Name: "probe", Version: "1", SyncedFolders: []sdk.SyncedFolderFactory{
			{Type: "myfs", New: func() sdk.SyncedFolder { return myfs{} }},
		}})
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// myfs is the synced folder of the plugin. It tells the guest what it was given.
type myfs struct{}

func (myfs) Usable(_ context.Context, m sdk.Machine) error {
	if why := os.Getenv(unusable); why != "" {
		return errors.New(why + " on " + m.Provider())
	}
	return nil
}

func (myfs) Enable(ctx context.Context, m sdk.Machine, folders []sdk.Folder) error {
	for _, f := range folders {
		if f.Options["fail"] == true {
			return errors.New("the share went away")
		}
		info, err := os.Stat(f.HostPath)
		line := fmt.Sprintf("myfs id=%s host=%s dir=%v guest=%s options=%v",
			f.ID, f.HostPath, err == nil && info.IsDir(), f.GuestPath, f.Options)
		if _, err := m.Execute(ctx, sdk.GuestCommand{Line: line}); err != nil {
			return err
		}
	}
	m.Output(fmt.Sprintf("myfs got %d", len(folders)))
	return nil
}

// installed stands for the plugins the user installed. It starts the test binary.
type installed struct {
	mu               sync.Mutex
	started, stopped int
}

func (*installed) FolderTypes() []string { return []string{"myfs"} }

func (i *installed) SyncedFolder(ctx context.Context, kind string, log func(string)) (sdk.SyncedFolder, func() error, error) {
	client, err := pluginhost.Start(ctx, pluginhost.Options{Path: os.Args[0], Log: log})
	if err != nil {
		return nil, nil, err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.started++
	return client.SyncedFolder(kind), func() error {
		i.mu.Lock()
		defer i.mu.Unlock()
		i.stopped++
		return client.Close()
	}, nil
}

func (i *installed) count(t *testing.T, want int) {
	t.Helper()
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.started != want || i.stopped != want {
		t.Errorf("started %d and stopped %d plugins, want %d", i.started, i.stopped, want)
	}
}

// plugged is setup with the plugin installed, on the provider "virtualbox"
// unless another is named.
func plugged(t *testing.T, programs *remote.Programs, provider string, lines ...string) (*harness.Harness, core.MachineContext, *uitest.Recorder, Options) {
	t.Helper()
	h := harness.New(t, vagrantfile(lines...))
	h.PluginTypes = config.PluginTypes{SyncedFolders: []string{"myfs"}}
	if err := h.Registry.RegisterProvider(h.World.Descriptor("virtualbox")); err != nil {
		t.Fatal(err)
	}
	h.Write("src/file", "x")
	h.Runner = programs
	m, said := remote.Machine(t, h, provider)
	return h, m, said, Options{Platform: h.Platform(), Runner: programs, Plugins: &installed{}}
}

func TestPluginCheck(t *testing.T) {
	noRsync := []string{"rsync"}
	const mine = `config.vm.synced_folder "src", "/src", type: "myfs"`
	for _, tt := range []struct {
		name, provider string
		missing        []string
		line           string
		want           error
		words          string
	}{
		{name: "named", provider: "fake", missing: noRsync,
			line: "config.vm.synced_folder \".\", \"/vagrant\", disabled: true\n  " + mine},
		{name: "a Windows guest path", provider: "virtualbox", line: `config.vm.synced_folder "src", "C:/src", type: "myfs"`},
		{name: "never by default", provider: "fake", missing: noRsync,
			line: "config.vm.allowed_synced_folder_types = [:myfs]", want: ErrNoDefaultType},
		{name: "passed over", provider: "fake", line: "config.vm.allowed_synced_folder_types = [:myfs, :rsync]"},
		{name: "owner", provider: "virtualbox", line: mine + `, owner: "u"`, want: ErrUnsupported, words: "owner"},
		{name: "group", provider: "virtualbox", line: mine + `, group: "g"`, want: ErrUnsupported, words: "group"},
		{name: "mount options", provider: "virtualbox", line: mine + `, mount_options: ["ro"]`,
			want: ErrUnsupported, words: "mount_options"},
		{name: "automount", provider: "virtualbox", line: mine + `, automount: true`, want: ErrUnsupported},
		{name: "symlinks", provider: "virtualbox", line: mine + `, SharedFoldersEnableSymlinksCreate: false`,
			want: ErrUnsupported},
		{name: "of nfs", provider: "virtualbox", line: mine + `, nfs_udp: false`, want: ErrUnsupported, words: "nfs_udp"},
		{name: "of smb", provider: "virtualbox", line: mine + `, smb_username: "u"`, want: ErrUnsupported},
		{name: "options of another type", provider: "virtualbox", line: mine + `, rsync__auto: true`},
		{name: "no guest path", provider: "virtualbox",
			line: `config.vm.synced_folder "src", type: "myfs", name: "n"`, want: ErrInvalid, words: "guest path"},
		{name: "missing host path", provider: "virtualbox",
			line: `config.vm.synced_folder "none", "/src", type: "myfs"`, want: ErrHostPath},
		{name: "host path to create", provider: "virtualbox",
			line: `config.vm.synced_folder "none", "/src", type: "myfs", create: true`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h, m, _, o := plugged(t, &remote.Programs{Missing: tt.missing}, tt.provider, tt.line)
			err := New(o).Check(m)
			if !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) ||
				tt.words != "" && !strings.Contains(err.Error(), tt.words) {
				t.Errorf("Check: %v, want %v %s", err, tt.want, tt.words)
			}
			if _, err := os.Stat(filepath.Join(h.Root, "none")); err == nil {
				t.Error("Check created a directory")
			}
			o.Plugins.(*installed).count(t, 0)
		})
	}

	// The plugin is gone, or vgo was given none.
	_, m, _, o := plugged(t, &remote.Programs{}, "virtualbox", mine)
	o.Plugins = nil
	if err := New(o).Check(m); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "No installed plugin") {
		t.Errorf("Check: %v", err)
	}
}

func TestPluginFolders(t *testing.T) {
	programs := &remote.Programs{}
	h, m, said, o := plugged(t, programs, "virtualbox",
		`config.vm.synced_folder ".", "/vagrant", disabled: true`,
		`config.vm.synced_folder "new", "/made", type: "myfs", create: true, myfs__level: 2, myfs__disabled: false`,
		`config.vm.synced_folder "src", "/a/longer/path", type: "myfs", id: "the-id"`,
		`config.vm.synced_folder "src", "/boxed"`)
	plugins := o.Plugins.(*installed)
	folders := New(o)

	host := &shareHost{}
	if err := folders.Prepare(context.Background(), m, host); err != nil {
		t.Fatal(err)
	}
	if len(host.calls) != 1 || len(host.calls[0]) != 1 || host.calls[0][0].Name != "boxed" {
		t.Errorf("shares %+v", host.calls)
	}
	if remembered, err := Remembered(m); err != nil || len(remembered) != 0 {
		t.Errorf("remembered %v, %v", remembered, err)
	}
	plugins.count(t, 0)

	// Without Prepare the directory is made all the same.
	if err := os.RemoveAll(filepath.Join(h.Root, "new")); err != nil {
		t.Fatal(err)
	}
	c := &remote.Communicator{}
	if err := folders.Enable(context.Background(), target(t, m, c)); err != nil {
		t.Fatal(err)
	}
	plugins.count(t, 1)
	// The built-in types first, then the shorter guest path.
	want := []string{
		"mount /boxed",
		fmt.Sprintf("exec myfs id=/made host=%s dir=true guest=/made options=map[level:2]", followed(t, h.Root, "new")),
		fmt.Sprintf("exec myfs id=the-id host=%s dir=true guest=/a/longer/path options=map[]", followed(t, h.Root, "src")),
	}
	if events := c.Events(); !slices.Equal(events, want) {
		t.Errorf("events\n%q\nwant\n%q", events, want)
	}
	for _, text := range []string{`Setting up "myfs" synced folders...`, "myfs got 2", " => /made"} {
		if !strings.Contains(said.Text(), text) {
			t.Errorf("%q is not in:\n%s", text, said.Text())
		}
	}
}

func TestPluginFoldersFail(t *testing.T) {
	for _, tt := range []struct{ name, unusable, line, words string }{
		{"unusable", "no kernel module", `config.vm.synced_folder "src", "/src", type: "myfs"`,
			"no kernel module on virtualbox"},
		{"enable", "", `config.vm.synced_folder "src", "/src", type: "myfs", myfs__fail: true`, "the share went away"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(unusable, tt.unusable)
			_, m, _, o := plugged(t, &remote.Programs{}, "virtualbox",
				`config.vm.synced_folder ".", "/vagrant", disabled: true`, tt.line)
			c := &remote.Communicator{}
			err := New(o).Enable(context.Background(), target(t, m, c))
			if !errors.Is(err, ErrPlugin) || !strings.Contains(err.Error(), `"myfs"`) ||
				!strings.Contains(err.Error(), tt.words) {
				t.Errorf("Enable: %v", err)
			}
			if events := c.Events(); len(events) != 0 {
				t.Errorf("events %v", events)
			}
			o.Plugins.(*installed).count(t, 1)
		})
	}
}

// Those who look for the rsync folders need no plugin.
func TestConfiguredPassesOverPluginFolders(t *testing.T) {
	_, m, _, o := plugged(t, &remote.Programs{}, "fake",
		`config.vm.synced_folder ".", "/vagrant", disabled: true`,
		`config.vm.synced_folder "src", "/mine", type: "myfs"`,
		`config.vm.synced_folder "src", "/copied", type: "rsync"`)
	o.Plugins = nil
	found, err := Configured(o, m)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].GuestPath != "/copied" {
		t.Errorf("folders %+v", found)
	}
}

// SPDX-License-Identifier: MIT

package virtualbox

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/platform"
)

// addShare adds a shared folder as somebody else would.
func (f *fakeVBox) addShare(id, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if vm := f.find(id); vm != nil {
		vm.shares = append(vm.shares, name)
	}
}

func TestSetSharesReplacesOnlyWhatVgoMade(t *testing.T) {
	h := newHarness(t, project)
	h.addBox()
	data := filepath.Join(h.project, "with space", `"quoted" $(x)`)
	h.folders.shares = []core.Share{
		{Name: "vagrant", HostPath: h.project, SymlinksCreate: true},
		{Name: "data", HostPath: data},
	}
	id := h.up().ID()
	for _, line := range []string{
		"setextradata " + id + " VBoxInternal2/SharedFoldersEnableSymlinksCreate/vagrant 1",
		"sharedfolder add " + id + " --name vagrant --hostpath " + h.project,
		"setextradata " + id + " VBoxInternal2/SharedFoldersEnableSymlinksCreate/data",
		"sharedfolder add " + id + " --name data --hostpath " + data,
	} {
		if !slices.Contains(h.vbox.changes(), line) {
			t.Errorf("did not run %q:\n%s", line, strings.Join(h.vbox.changes(), "\n"))
		}
	}

	h.vbox.setState(id, "poweroff")
	h.vbox.addShare(id, "theirs")
	h.folders.shares = []core.Share{{Name: "vagrant", HostPath: h.project, SymlinksCreate: true}}
	h.up()
	if got := h.only().shares; !slices.Equal(got, []string{"theirs", "vagrant"}) {
		t.Errorf("shares = %q", got)
	}
	// What a removed folder allowed is taken back.
	if !slices.Contains(h.vbox.changes(), "setextradata "+id+" VBoxInternal2/SharedFoldersEnableSymlinksCreate/data") {
		t.Error("the setting of the removed folder stayed")
	}
	if n := strings.Count(h.ui.Text("warn"), "SharedFoldersEnableSymlinksCreate` option enabled"); n != 1 {
		t.Errorf("warned %d times about links", n)
	}
}

// A snapshot taken before a folder left the Vagrantfile still has it.
func TestSetSharesRemovesAFolderThatCameBack(t *testing.T) {
	h := newHarness(t, project)
	h.addBox()
	h.folders.shares = []core.Share{{Name: "gone", HostPath: h.project}}
	id := h.up().ID()
	h.vbox.setState(id, "poweroff")
	h.folders.shares = nil
	h.up()
	h.vbox.setState(id, "poweroff")
	h.vbox.addShare(id, "gone")
	h.up()
	if got := h.only().shares; len(got) != 0 {
		t.Errorf("shares = %q", got)
	}
}

func TestSetSharesRefusesBeforeChanging(t *testing.T) {
	h := newHarness(t, project)
	h.addBox()
	id := h.up().ID()
	h.vbox.setState(id, "poweroff")
	host := h.machine().Provider().(core.SharedFolderHost)
	before := len(h.vbox.changes())
	abs := h.project
	for name, shares := range map[string][]core.Share{
		"empty name":      {{Name: "", HostPath: abs}},
		"an option":       {{Name: "--transient", HostPath: abs}},
		"a path":          {{Name: "a/b", HostPath: abs}},
		"a new line":      {{Name: "a\nb", HostPath: abs}},
		"twice":           {{Name: "a", HostPath: abs}, {Name: "a", HostPath: abs}},
		"relative":        {{Name: "a", HostPath: "data"}},
		"an option as it": {{Name: "a", HostPath: "--automount"}},
	} {
		if err := host.SetShares(t.Context(), shares); !errors.Is(err, ErrShareInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if ran := h.vbox.changes()[before:]; len(ran) != 0 {
		t.Errorf("ran %q", ran)
	}
}

func TestHostPath(t *testing.T) {
	windows := &provider{backend: &backend{Options: Options{Platform: platform.Platform{OS: "windows"}}}}
	for in, want := range map[string]string{
		"C:/Users/me/a b": `\\?\C:\Users\me\a b`,
		`D:\`:             `D:\`,
		`\\server\share`:  `\\server\share`,
	} {
		if got := windows.hostPath(in); got != want {
			t.Errorf("hostPath(%q) = %q, want %q", in, got, want)
		}
	}
	linux := &provider{backend: &backend{Options: Options{Platform: platform.Platform{OS: "linux"}}}}
	if got := linux.hostPath(`/a\b`); got != `/a\b` {
		t.Errorf("hostPath = %q", got)
	}
}

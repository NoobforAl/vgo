// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/NoobforAl/vgo/internal/communicator/winrm"
	guestos "github.com/NoobforAl/vgo/internal/guest"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/provision"
	"github.com/NoobforAl/vgo/internal/syncedfolder"
	"github.com/NoobforAl/vgo/test/fakes/winrmfake"
)

// windowsMachine is a fake WinRM endpoint behind the forwarded port of the fake
// VirtualBox, which answers as a Windows that is all well. The provider runs
// with the real communicator, guest, synced folders and provisioners.
type windowsMachine struct {
	h      *harness
	server *winrmfake.Server

	mu      sync.Mutex
	scripts []string
}

func (w *windowsMachine) handle(_ context.Context, c winrmfake.Command) winrmfake.Result {
	text := c.Text()
	w.mu.Lock()
	w.scripts = append(w.scripts, text)
	w.mu.Unlock()
	switch {
	case strings.Contains(text, "shutdown.exe /s"):
		for _, vm := range w.h.vbox.machines() {
			w.h.vbox.setState(vm.id, "poweroff")
		}
	case strings.Contains(text, "$kind = $line.Substring(0, 1)"): // an upload
		return winrmfake.Result{Stdout: "vgo-ok " + strconv.Itoa(strings.Count(string(c.Stdin), "\r\nF"))}
	}
	return winrmfake.Result{Stdout: "said by the machine\r\n"}
}

// ran returns how many scripts held the text.
func (w *windowsMachine) ran(text string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, s := range w.scripts {
		if strings.Contains(s, text) {
			n++
		}
	}
	return n
}

// newWindows returns a harness of a Windows project with the lines added.
func newWindows(t *testing.T, lines ...string) *windowsMachine {
	t.Helper()
	w := &windowsMachine{}
	w.server = winrmfake.Start(t, winrmfake.Options{User: "vagrant", Password: "vagrant", Handler: w.handle})
	body := append([]string{
		`config.vm.communicator = "winrm"`,
		`config.winrm.transport = :plaintext`,
		`config.vm.network "forwarded_port", guest: 5985, host: ` + strconv.Itoa(w.server.Port) + `, id: "winrm"`,
	}, lines...)
	w.h = newHarness(t, configured(strings.Join(body, "\n")))
	w.h.tune = func(o *Options) {
		o.ConnectWinRM = winrm.Connect
		o.DetectGuest = guestos.Detect
		host := platform.Platform{OS: "linux", LookupEnv: o.Platform.LookupEnv, UserHomeDir: o.Platform.UserHomeDir}
		o.Folders = syncedfolder.New(syncedfolder.Options{Platform: host, Runner: w.h.vbox})
		o.Provisioning = provision.New(provision.Options{Platform: host, Runner: w.h.vbox})
	}
	w.h.addBox()
	return w
}

func TestWindowsUp(t *testing.T) {
	w := newWindows(t,
		`config.vm.guest = :windows`,
		`config.vm.synced_folder "data", "C:/data", create: true`,
		`config.vm.provision "shell", inline: "Write-Output hello", env: {"WHO" => "you"}`,
		`config.vm.provision "shell", inline: "Write-Output plainly", privileged: false`,
		`config.vm.provision "file", source: "note.txt", destination: "C:\\tmp\\note.txt"`,
	)
	h := w.h
	if err := os.WriteFile(filepath.Join(h.project, "note.txt"), []byte("n"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := h.up().ID()

	h.said("WinRM address: 127.0.0.1:" + strconv.Itoa(w.server.Port))
	h.said("Machine booted and ready!")
	h.said("said by the machine")
	if h.guest.secured != 0 || len(h.guest.detected) != 0 {
		t.Error("the SSH side was used")
	}
	// Both folders, each as a link to its share.
	for text, n := range map[string]int{
		"$point = '/vagrant'\n$name = 'vagrant'\n": 1, "$point = 'C:/data'\n$name = 'C:_data'\n": 1,
		"Schedule.Service": 1, // only the privileged provisioner
	} {
		if got := w.ran(text); got != n {
			t.Errorf("%q ran %d times, want %d", text, got, n)
		}
	}
	// The scripts go to Windows, with an extension it needs.
	var uploads, secrets []string
	for _, c := range w.server.Commands() {
		if strings.Contains(c.Script(), "$kind = $line.Substring(0, 1)") {
			uploads = append(uploads, string(c.Stdin))
		}
		if s := c.Secret(); s != "" {
			secrets = append(secrets, s)
		}
	}
	if len(uploads) != 3 || !slices.Equal(secrets, []string{"vagrant"}) {
		t.Fatalf("%d uploads, secrets %q", len(uploads), secrets)
	}
	// The privileged one is inside the script of its task, in base64.
	if w.ran(`-ExecutionPolicy Bypass -OutputFormat Text -File C:\tmp\vagrant-shell.ps1`) != 1 {
		t.Errorf("the plain script was not run once: %q", w.scripts)
	}

	before := len(h.vbox.changes())
	must(h, "halt")
	if w.ran("shutdown.exe /s /t 1") != 1 || h.state(id) != "poweroff" {
		t.Errorf("not shut down: state %q", h.state(id))
	}
	if ran := h.since(before); slices.Contains(ran, "controlvm "+id+" poweroff") {
		t.Errorf("the power was cut: %q", ran)
	}
}

func TestWindowsDetectedAndReloaded(t *testing.T) {
	w := newWindows(t)
	w.h.up()
	if w.ran("Test-Path -LiteralPath $env:SystemRoot") != 1 {
		t.Errorf("the guest was not asked: %q", w.scripts)
	}
	must(w.h, "reload")
	if w.ran("shutdown.exe /s") != 1 {
		t.Errorf("reload did not shut Windows down: %q", w.scripts)
	}
}

func TestWindowsRunningProvision(t *testing.T) {
	w := newWindows(t, `config.vm.provision "shell", inline: "Write-Output again", privileged: false`)
	w.h.up()
	must(w.h, "provision")
	if n := w.ran("$kind = $line.Substring(0, 1)"); n < 2 {
		t.Errorf("uploaded %d times", n)
	}
}

func TestWindowsRefusals(t *testing.T) {
	for setting, lines := range map[string][]string{
		"the address of the network on adapter 2": {`config.vm.network "private_network", ip: "192.168.56.10"`},
		`config.vm.hostname "web.local"`:          {`config.vm.hostname = "web.local"`},
		`config.vm.guest "debian"`:                {`config.vm.guest = :debian`},
		"config.vm.cloud_init":                    {`config.vm.cloud_init content_type: "text/cloud-config", inline: "x"`},
		`the type "rsync" in a Windows guest`:     {`config.vm.synced_folder "data", "/srv", type: "rsync", create: true`},
		"owner, group and mount_options":          {`config.vm.synced_folder "data", "/srv", owner: "me", create: true`},
		`the type "ansible_local"`:                {`config.vm.provision "ansible_local", playbook: "p.yml"`},
		"powershell_elevated_interactive":         {`config.vm.provision "shell", inline: "x", powershell_elevated_interactive: true`},
	} {
		t.Run(setting, func(t *testing.T) {
			w := newWindows(t, lines...)
			_, err := w.h.run("up")
			if err == nil || !strings.Contains(err.Error(), setting) {
				t.Errorf("up = %v, want it to name %q", err, setting)
			}
			if ran := w.h.vbox.changes(); len(ran) != 0 {
				t.Errorf("ran %q", ran)
			}
			if len(w.server.Commands()) != 0 {
				t.Errorf("asked the machine: %q", w.scripts)
			}
		})
	}
}

func TestWindowsThatNeverAnswers(t *testing.T) {
	w := newWindows(t, "config.vm.boot_timeout = 1", "config.winrm.retry_delay = 0")
	w.server.Refuse(1 << 30)
	_, err := w.h.run("up")
	if !errors.Is(err, ErrBootTimeout) || !errors.Is(err, winrm.ErrNotReady) {
		t.Errorf("up = %v", err)
	}
}

func TestLoopbackPort(t *testing.T) {
	w := newWindows(t, `config.vm.network "forwarded_port", guest: 3389, host: 33890, host_ip: "192.0.2.1", id: "rdp"`)
	m := w.h.up()
	ports, ok := m.Provider().(interface {
		LoopbackPort(context.Context, int) (int, bool, error)
	})
	if !ok {
		t.Fatal("the provider says nothing about ports")
	}
	// What listens on 127.0.0.1 behind a rule of another address is not the
	// machine.
	for guest, want := range map[int]int{5985: w.server.Port, 3389: 0, 22: 2222} {
		port, running, err := ports.LoopbackPort(t.Context(), guest)
		if port != want || !running || err != nil {
			t.Errorf("port of %d = %d, %v, %v; want %d", guest, port, running, err, want)
		}
	}
	must(w.h, "halt")
	if _, running, err := ports.LoopbackPort(t.Context(), 5985); running || err != nil {
		t.Errorf("a machine that is off: %v, %v", running, err)
	}
}

//go:build integration

package integration

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// vagrantfile replaces the one "init" wrote with one that has the settings.
func (r *run) vagrantfile(settings string) {
	r.t.Helper()
	r.boxVagrantfile(boxName, settings)
}

// boxVagrantfile is vagrantfile with another box. The file "init" wrote goes,
// as it would be read instead.
func (r *run) boxVagrantfile(box, settings string) {
	r.t.Helper()
	if err := os.Remove(filepath.Join(r.project, "Vagrantfile.hcl")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.t.Fatal(err)
	}
	content := "Vagrant.configure(\"2\") do |config|\n  config.vm.box = \"" + box + "\"\n" +
		settings + "\nend\n"
	if err := os.WriteFile(filepath.Join(r.project, "Vagrantfile"), []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// mark is what a file in the machine holds, to tell the states of it apart.
func (r *run) mark(value string) {
	r.t.Helper()
	r.ok("ssh", "-c", "echo "+value+" > mark && sync")
}

func (r *run) marked(value string) {
	r.t.Helper()
	expect(r.t, r.ok("ssh", "-c", "cat mark"), value)
}

func TestVirtualBoxReloadSuspendSnapshot(t *testing.T) {
	r, _ := start(t)
	r.ok("up")
	r.mark("one")

	// The box waits 30 minutes for an answer, longer than r.vgo lets vgo run.
	r.vagrantfile(`  config.vm.network "forwarded_port", guest: 80, host: 8391, auto_correct: true
  config.vm.boot_timeout = 600`)
	r.ok("reload")
	expect(t, r.ok("port"), "80 (guest)")
	r.marked("one")
	r.ok("reload", "--force")
	r.marked("one")

	r.ok("suspend")
	expect(t, r.ok("status"), "saved")
	r.ok("resume")
	expect(t, r.ok("status"), "running")
	r.marked("one")

	// A snapshot of the running machine, which a restore resumes.
	r.ok("snapshot", "save", "base")
	expect(t, r.ok("snapshot", "list"), "base")
	// Tab offers the name, which vgo reads from VirtualBox's own files.
	expect(t, r.ok("autocomplete", "complete", "zsh", "--", "snapshot", "restore", ""), "base\tsnapshot")
	expect(t, r.ok("autocomplete", "complete", "zsh", "--", "snapshot", "delete", "default", ""), "base\tsnapshot")
	r.mark("two")
	r.marked("two")
	r.ok("snapshot", "restore", "base")
	r.marked("one")

	r.ok("snapshot", "push")
	r.mark("three")
	// Once the machine did not answer after this, for a reason not known. The
	// log would show more.
	log := r.ok("--debug-timestamp", "snapshot", "pop")
	expect(t, log, "VBoxManage starts")
	expect(t, log, "step=virtualbox.boot")
	expect(t, log, "limit=10m0s")
	r.marked("one")
	if out := r.ok("snapshot", "list"); strings.Contains(out, "push_") {
		t.Error("the pushed snapshot is still there")
	}

	// A snapshot of the stopped machine, which a restore boots.
	r.ok("halt")
	r.ok("snapshot", "save", "off")
	r.ok("snapshot", "restore", "off")
	expect(t, r.ok("status"), "running")
	r.marked("one")

	r.ok("snapshot", "restore", "base", "--no-start")
	expect(t, r.ok("status"), "saved")
	r.ok("up")
	r.marked("one")

	r.ok("snapshot", "delete", "off")
	r.ok("snapshot", "delete", "base")
	r.ok("destroy", "--force")
	expect(t, r.ok("status"), "not created")
}

func TestVirtualBoxNoneCommunicator(t *testing.T) {
	r, _ := start(t)
	r.vagrantfile(`  config.vm.communicator = "none"`)

	expect(t, r.ok("up"), "'none' communicator")
	expect(t, r.ok("status"), "running")
	if out, err := r.vgo("ssh", "-c", "true"); err == nil {
		t.Error("ssh did not fail")
	} else {
		expect(t, out, "'none' communicator")
	}

	r.ok("suspend")
	expect(t, r.ok("status"), "saved")
	r.ok("resume")
	expect(t, r.ok("status"), "running")
	expect(t, r.ok("halt"), "cannot ask it to shut")
	expect(t, r.ok("status"), "poweroff")
	r.ok("up")
	r.ok("reload")

	r.ok("destroy", "--force")
	expect(t, r.ok("status"), "not created")
}

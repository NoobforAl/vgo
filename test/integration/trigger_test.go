//go:build integration

package integration

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// noteCommand is a run.inline that appends a word to triggers.log in the
// directory vgo was started in.
func noteCommand(word string) string {
	if runtime.GOOS == "windows" {
		return "Add-Content -Path triggers.log -Value " + word
	}
	return "sh -c 'echo " + word + " >> triggers.log'"
}

func TestVirtualBoxTriggers(t *testing.T) {
	r, _ := start(t)
	note := func(word string) string { return `run: {inline: "` + noteCommand(word) + `"}` }
	r.vagrantfile(`  config.trigger.before :up, ` + note("before-up") + `
  config.trigger.after :up, run_remote: {inline: "echo from-trigger > trigger-mark", privileged: false}
  config.trigger.before :halt, info: "about to halt", ` + note("before-halt") + `
  config.trigger.before :provision, abort: 9
  config.trigger.after :destroy do |t|
    t.run = {inline: "` + noteCommand("after-destroy") + `"}
  end`)

	expect(t, r.ok("up"), "Running action triggers after up")
	expect(t, r.ok("ssh", "-c", "cat trigger-mark"), "from-trigger")

	out, err := r.vgo("provision")
	exit, ok := errors.AsType[*exec.ExitError](err)
	if !ok || exit.ExitCode() != 9 {
		t.Errorf("provision with an aborting trigger ended with %v, want the status 9", err)
	}
	expect(t, out, "configured to abort")

	expect(t, r.ok("halt"), "about to halt")
	r.ok("destroy", "--force")

	log, err := os.ReadFile(filepath.Join(r.project, "triggers.log"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"before-up", "before-halt", "after-destroy"}
	if got := strings.Fields(string(log)); !slices.Equal(got, want) {
		t.Errorf("the host triggers ran as %q, want %q", got, want)
	}
}

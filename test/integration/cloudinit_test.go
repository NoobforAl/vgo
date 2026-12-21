//go:build integration

package integration

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cloudInitBox = "vgo-test/alpine-cloud-init"

// cloudInitImage is what a box maker sets for cloud-init on this box, as shell
// words. The cloud-init of Alpine 3.19 needs py3-netifaces. Left alone, it
// rewrites the network and restarts sshd, which OpenRC then refuses to start
// ("net-online would not start"), and it resizes the disk with a program the
// box does not have.
const cloudInitImage = "'network: {config: disabled}' 'ssh_pwauth: unchanged' " +
	"'ssh_deletekeys: false' 'resize_rootfs: false'"

// boxEntries lists the files in a box archive (a tar file, which may be
// compressed).
func boxEntries(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path) //nolint:gosec // a file of the test
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var reader io.Reader = f
	if gz, err := gzip.NewReader(f); err == nil {
		reader = gz
	} else if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	var names []string
	tr := tar.NewReader(reader)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		names = append(names, h.Name)
	}
}

// The test box has no cloud-init, so the test makes a box that has it: it
// installs cloud-init in a machine and packages that. A machine of the new box
// then waits for cloud-init, which applies the user data of the project, and
// that machine is packaged again without its seed image.
func TestVirtualBoxCloudInit(t *testing.T) {
	r, _ := start(t)
	r.ok("up")
	r.ok("ssh", "-c", "sudo apk add --no-cache cloud-init py3-netifaces && sudo setup-cloud-init && "+
		"printf '%s\\n' "+cloudInitImage+" | sudo tee /etc/cloud/cloud.cfg.d/99-vgo-test.cfg")
	r.ok("package", "--output", "cloud-init.box")
	r.ok("destroy", "--force")
	r.ok("box", "add", "--name", cloudInitBox, "cloud-init.box")

	r.boxVagrantfile(cloudInitBox, `  config.vm.cloud_init content_type: "text/cloud-config",
    inline: "hostname: from-cloud-init\nruncmd:\n  - [sh, -c, \"echo ran-by-cloud-init > /var/tmp/cloud-init-ran\"]\n"`)
	up := r.ok("up")
	expect(t, up, "Waiting for cloud init to finish running")
	expect(t, r.ok("ssh", "-c", "hostname"), "from-cloud-init")
	expect(t, r.ok("ssh", "-c", "cat /var/tmp/cloud-init-ran"), "ran-by-cloud-init")
	expect(t, r.ok("ssh", "-c", "sudo cloud-init status"), "done")

	// A second boot does not wait again: cloud-init ran for this machine.
	r.ok("halt")
	if again := r.ok("up"); strings.Contains(again, "Waiting for cloud init") {
		t.Error("up waited for cloud-init a second time")
	}

	r.ok("package", "--output", "again.box")
	for _, name := range boxEntries(t, filepath.Join(r.project, "again.box")) {
		if strings.HasSuffix(strings.ToLower(name), ".iso") {
			t.Errorf("the box holds the seed image %s", name)
		}
	}
	r.ok("destroy", "--force")
	r.ok("box", "remove", cloudInitBox)
	expect(t, r.ok("status"), "not created")
}

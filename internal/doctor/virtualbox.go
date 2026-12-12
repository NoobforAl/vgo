// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package doctor

import (
	"context"
	"fmt"
	"strings"

	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
)

// findVBoxManage returns the path of VBoxManage, or "" when it is not found.
func (d Doctor) findVBoxManage() string {
	return driver.Find(d.Runner, d.Platform, isFile)
}

func (d Doctor) checkVirtualBox(ctx context.Context, h *host) Result {
	r := Result{ID: "virtualbox", Status: Warn}
	path := d.findVBoxManage()
	if path == "" {
		r.Message = "VirtualBox was not found"
		r.Fix = d.installFix("virtualbox", "install VirtualBox and make sure VBoxManage is on PATH")
		return r
	}
	h.vboxFound = true

	var res process.Result
	var err error
	// VBoxManage sometimes prints nothing, so Vagrant asks up to three times.
	for range 3 {
		res, err = d.run(ctx, process.Command{Path: path, Args: []string{"--version"}, Shield: true})
		if err != nil || len(strings.TrimSpace(string(res.Stdout))) > 0 {
			break
		}
	}
	if err != nil {
		h.virtualbox = unknown
		r.Message = fmt.Sprintf("could not run %s: %v", path, err)
		r.Fix = "reinstall VirtualBox"
		return r
	}

	all := string(res.Stdout) + string(res.Stderr)
	lower := strings.ToLower(all)
	switch {
	case strings.Contains(lower, "vboxdrv kernel module is not loaded"),
		strings.Contains(lower, "virtualbox kernel modules are not loaded"):
		r.Message = "the VirtualBox kernel module is not loaded"
		r.Fix = "load the vboxdrv module (for example \"sudo /sbin/vboxconfig\")"
		return r
	case strings.Contains(all, "Please install"):
		r.Message = "the VirtualBox installation is incomplete"
		r.Fix = "install the VirtualBox kernel module package and your kernel headers"
		return r
	}

	version := driver.ParseVersion(string(res.Stdout))
	if res.ExitCode != 0 || version == "" {
		h.virtualbox = unknown
		r.Message = fmt.Sprintf("%s did not report a version (exit status %d)", path, res.ExitCode)
		r.Fix = "reinstall VirtualBox"
		return r
	}

	switch {
	case driver.Broken(version):
		r.Message = "VirtualBox " + version + " is broken and cannot be used"
		r.Fix = "upgrade VirtualBox"
	case !driver.Supported(version):
		r.Message = fmt.Sprintf("VirtualBox %s is not supported; supported versions are %s",
			version, strings.Join(driver.SupportedVersions(), ", "))
		r.Fix = "install a supported version of VirtualBox"
	default:
		h.virtualbox = available
		r.Status = OK
		r.Message = fmt.Sprintf("VirtualBox %s at %s", version, path)
	}
	return r
}

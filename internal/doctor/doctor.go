// Package doctor checks, without changing anything, whether this machine can run
// vgo environments.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
)

// Status is the outcome of one check.
type Status string

// The outcomes a check can have. A check that cannot find out is Skip or Warn,
// never OK.
const (
	OK   Status = "ok"
	Warn Status = "warn"
	Fail Status = "fail"
	Skip Status = "skip"
)

// Result is what one check found.
type Result struct {
	ID      string
	Status  Status
	Message string
	// Fix suggests what to do. It is empty when nothing needs doing.
	Fix string
}

// defaultTimeout limits each program a check runs.
const defaultTimeout = 15 * time.Second

// Doctor runs the checks.
type Doctor struct {
	Platform platform.Platform
	Runner   process.Runner
	// Timeout limits each program run. Zero means 15 seconds.
	Timeout time.Duration
	// Root is where /proc and /dev are looked for. Empty means "/".
	Root string
	// PluginTypes are what the installed plugins add to a Vagrantfile.
	PluginTypes config.PluginTypes
}

// availability says whether a provider can be used.
type availability int

const (
	unavailable availability = iota
	available
	unknown
)

// host holds what earlier checks learned and later ones need.
type host struct {
	powershell string
	// virtOff means CPU virtualisation is known to be disabled.
	virtOff bool
	// hypervisor means Windows reported a running hypervisor.
	hypervisor bool

	virtualbox availability
	// vboxFound means VBoxManage exists, usable or not.
	vboxFound bool
	docker    availability
	hyperv    availability
	libvirt   availability
}

// Run performs every check and returns the results in a fixed order.
func (d Doctor) Run(ctx context.Context) []Result {
	h := &host{}
	// PowerShell is looked at first because other Windows checks run through it.
	powershell := d.checkPowerShell(ctx, h)
	virt := d.checkVirtualization(ctx, h)
	vbox := d.checkVirtualBox(ctx, h)
	hyperv := d.checkHyperV(ctx, h)
	libvirt := d.checkLibvirt(ctx, h)
	cli, daemon := d.checkDocker(ctx, h)

	return []Result{
		d.checkHost(),
		virt,
		vbox,
		hyperv,
		libvirt,
		cli,
		daemon,
		checkProvider(h),
		d.checkSSH(ctx),
		d.checkRsync(ctx),
		powershell,
		d.checkDiskSpace(),
		d.checkHomeDirectory(),
		d.checkProjectState(),
		d.checkProjectConfig(),
		d.checkGo(ctx),
	}
}

// run starts a program with the timeout. A non-zero exit status is in the
// result, not the error.
func (d Doctor) run(ctx context.Context, c process.Command) (process.Result, error) {
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := d.Runner.Run(ctx, c)
	if err != nil {
		return res, fmt.Errorf("check: %w", err)
	}
	return res, nil
}

// output runs a program that is expected to succeed and returns its standard
// output without surrounding space.
func (d Doctor) output(ctx context.Context, c process.Command) (string, error) {
	res, err := d.run(ctx, c)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "", errors.New("timed out")
	case err != nil:
		return "", err
	case res.ExitCode != 0:
		if line := firstLine(string(res.Stderr)); line != "" {
			return "", fmt.Errorf("exit status %d: %s", res.ExitCode, line)
		}
		return "", fmt.Errorf("exit status %d", res.ExitCode)
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// isFile reports whether path is a regular file.
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info != nil && info.Mode().IsRegular()
}

// installFix suggests "vgo install" on Windows and manual steps elsewhere.
func (d Doctor) installFix(tool, elsewhere string) string {
	if d.Platform.OS == "windows" {
		return "run \"vgo install " + tool + "\""
	}
	return elsewhere
}

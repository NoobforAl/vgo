package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/state"
)

// The PowerShell scripts only read. Each stops at the first error so that a
// failed query is never mistaken for an answer.
const (
	versionScript = "$PSVersionTable.PSVersion.ToString()"
	// Output is "HypervisorPresent,VirtualizationFirmwareEnabled". Windows hides
	// the second value while a hypervisor is running.
	virtScript = "$ErrorActionPreference='Stop'; " +
		"$c = Get-CimInstance -ClassName Win32_ComputerSystem; " +
		"$p = @(Get-CimInstance -ClassName Win32_Processor)[0]; " +
		"\"$($c.HypervisorPresent),$($p.VirtualizationFirmwareEnabled)\""
	// The vmms service exists only where Hyper-V is enabled. The wildcard makes
	// a missing service an empty answer rather than an error.
	hypervScript = "$ErrorActionPreference='Stop'; " +
		"$s = Get-Service -Name 'vmms*'; " +
		"if ($s) { [string]@($s)[0].Status } else { 'absent' }"
)

const minFreeBytes = 10 << 30

func (d Doctor) powershellCommand(path, script string) process.Command {
	return process.Command{Path: path, Args: []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script}}
}

func (d Doctor) checkHost() Result {
	p := d.Platform
	r := Result{ID: "host", Status: OK, Message: p.OS + "/" + p.Arch}
	if !slices.Contains([]string{"windows", "linux", "darwin"}, p.OS) || !slices.Contains([]string{"amd64", "arm64"}, p.Arch) {
		r.Status = Warn
		r.Message += " is not a platform vgo supports"
		r.Fix = "use Windows, Linux or macOS on amd64 or arm64"
	}
	return r
}

func (d Doctor) checkPowerShell(ctx context.Context, h *host) Result {
	r := Result{ID: "powershell", Status: Warn}
	if d.Platform.OS != "windows" {
		r.Status = Skip
		r.Message = "only needed on Windows"
		return r
	}
	var path string
	for _, name := range []string{"powershell", "pwsh"} {
		if found, err := d.Runner.LookPath(name); err == nil {
			path = found
			break
		}
	}
	if path == "" {
		r.Message = "PowerShell was not found"
		r.Fix = "add PowerShell to PATH"
		return r
	}
	version, err := d.output(ctx, d.powershellCommand(path, versionScript))
	if err != nil || version == "" {
		r.Message = "could not get the PowerShell version"
		if err != nil {
			r.Message += ": " + err.Error()
		}
		r.Fix = "check that PowerShell starts"
		return r
	}
	h.powershell = path
	major, _, _ := strings.Cut(version, ".")
	if major == "1" || major == "2" {
		r.Message = "PowerShell " + version + " is too old"
		r.Fix = "install PowerShell 3 or newer"
		return r
	}
	r.Status = OK
	r.Message = "PowerShell " + version
	return r
}

func (d Doctor) checkVirtualization(ctx context.Context, h *host) Result {
	switch d.Platform.OS {
	case "windows":
		return d.windowsVirtualization(ctx, h)
	case "linux":
		return d.linuxVirtualization(h)
	case "darwin":
		return d.darwinVirtualization(ctx, h)
	}
	return Result{ID: "virtualization", Status: Skip, Message: "cannot be checked on " + d.Platform.OS}
}

const firmwareFix = "enable Intel VT-x or AMD-V in the firmware (BIOS/UEFI) settings; " +
	"inside a virtual machine, enable nested virtualisation"

func (d Doctor) windowsVirtualization(ctx context.Context, h *host) Result {
	r := Result{ID: "virtualization", Status: Skip}
	if h.powershell == "" {
		r.Message = "cannot be checked without PowerShell"
		return r
	}
	out, err := d.output(ctx, d.powershellCommand(h.powershell, virtScript))
	if err != nil {
		r.Message = "could not be checked: " + err.Error()
		return r
	}
	hypervisor, firmware, _ := strings.Cut(out, ",")
	switch {
	case strings.EqualFold(hypervisor, "True"):
		h.hypervisor = true
		r.Status = OK
		r.Message = "CPU virtualisation is enabled (a hypervisor is running)"
	case strings.EqualFold(hypervisor, "False") && strings.EqualFold(firmware, "True"):
		r.Status = OK
		r.Message = "CPU virtualisation is enabled"
	case strings.EqualFold(hypervisor, "False") && strings.EqualFold(firmware, "False"):
		h.virtOff = true
		r.Status = Warn
		r.Message = "CPU virtualisation is disabled"
		r.Fix = firmwareFix
	default:
		r.Message = fmt.Sprintf("Windows did not say whether virtualisation is enabled (%q)", out)
	}
	return r
}

func (d Doctor) rooted(path string) string {
	root := d.Root
	if root == "" {
		root = "/"
	}
	return filepath.Join(root, path)
}

func (d Doctor) linuxVirtualization(h *host) Result {
	r := Result{ID: "virtualization", Status: Skip}
	if d.Platform.Arch != "amd64" && d.Platform.Arch != "386" {
		r.Message = "cannot be checked on " + d.Platform.Arch
		return r
	}
	info, err := os.ReadFile(d.rooted("proc/cpuinfo"))
	if err != nil {
		r.Message = "could not be checked: " + err.Error()
		return r
	}
	var flags []string
	for line := range strings.Lines(string(info)) {
		if key, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(key) == "flags" {
			flags = strings.Fields(value)
			break
		}
	}
	if flags == nil {
		r.Message = "/proc/cpuinfo lists no CPU flags"
		return r
	}
	if !slices.Contains(flags, "vmx") && !slices.Contains(flags, "svm") {
		h.virtOff = true
		r.Status = Warn
		r.Message = "the CPU does not report virtualisation support"
		r.Fix = firmwareFix
		return r
	}
	// The CPU flag can be present while the firmware has the feature off; the
	// KVM device shows that the kernel could use it.
	if _, err := os.Stat(d.rooted("dev/kvm")); err != nil {
		r.Status = Warn
		r.Message = "the CPU supports virtualisation, but /dev/kvm is missing, so it may be disabled"
		if !errors.Is(err, fs.ErrNotExist) {
			r.Message = "the CPU supports virtualisation, but /dev/kvm cannot be read: " + err.Error()
		}
		r.Fix = firmwareFix
		return r
	}
	r.Status = OK
	r.Message = "CPU virtualisation is enabled"
	return r
}

func (d Doctor) darwinVirtualization(ctx context.Context, h *host) Result {
	r := Result{ID: "virtualization", Status: Skip}
	out, err := d.output(ctx, process.Command{Path: "sysctl", Args: []string{"-n", "kern.hv_support"}})
	switch {
	case err != nil:
		r.Message = "could not be checked: " + err.Error()
	case out == "1":
		r.Status = OK
		r.Message = "CPU virtualisation is available"
	case out == "0":
		h.virtOff = true
		r.Status = Warn
		r.Message = "macOS reports no virtualisation support"
		r.Fix = "use a Mac that supports virtualisation; inside a virtual machine, enable nested virtualisation"
	default:
		r.Message = fmt.Sprintf("unexpected answer from sysctl: %q", out)
	}
	return r
}

func (d Doctor) checkHyperV(ctx context.Context, h *host) Result {
	r := Result{ID: "hyperv", Status: Skip}
	if d.Platform.OS != "windows" {
		r.Message = "Hyper-V exists only on Windows"
		return r
	}
	if h.powershell == "" {
		h.hyperv = unknown
		r.Message = "cannot be checked without PowerShell"
		return r
	}
	out, err := d.output(ctx, d.powershellCommand(h.powershell, hypervScript))
	if err != nil || out == "" {
		h.hyperv = unknown
		r.Message = "could not be checked"
		if err != nil {
			r.Message += ": " + err.Error()
		}
		return r
	}
	if out == "absent" {
		if h.hypervisor && h.vboxFound {
			r.Status = Warn
			r.Message = "Hyper-V is not enabled, but a hypervisor is running (WSL2 or a Windows security feature); " +
				"VirtualBox may run slowly"
			r.Fix = "if VirtualBox is slow, turn off WSL2 and memory integrity"
			return r
		}
		r.Status = OK
		r.Message = "Hyper-V is not enabled"
		return r
	}
	if out == "Running" {
		h.hyperv = available
		r.Status = OK
		r.Message = "Hyper-V is enabled"
	} else {
		r.Status = Warn
		r.Message = "Hyper-V is enabled, but its management service is " + strings.ToLower(out)
		r.Fix = "start the \"Hyper-V Virtual Machine Management\" service"
	}
	if h.vboxFound {
		r.Status = Warn
		r.Message += "; it can slow VirtualBox down"
		if r.Fix == "" {
			r.Fix = "if VirtualBox is slow, disable the Hyper-V Windows feature"
		}
	}
	return r
}

// checkLibvirt asks libvirt the question the provider asks first.
func (d Doctor) checkLibvirt(ctx context.Context, h *host) Result {
	r := Result{ID: "libvirt", Status: Skip}
	if d.Platform.OS != "linux" || d.Platform.Arch != "amd64" {
		r.Message = "vgo uses libvirt only on Linux on amd64"
		return r
	}
	virsh, err := d.Runner.LookPath("virsh")
	if err != nil {
		r.Message = "virsh was not found; only the libvirt provider needs it"
		return r
	}
	uri := config.DefaultLibvirtURI
	if d.Platform.LookupEnv != nil {
		if set, _ := d.Platform.LookupEnv(config.LibvirtURIVariable); set != "" {
			uri = set
		}
	}
	r.Status = Warn
	if !config.ValidLibvirtURI(uri) {
		r.Message = config.LibvirtURIVariable + " is " + uri + ", which vgo does not support"
		r.Fix = "set it to " + config.DefaultLibvirtURI + ", or unset it"
		return r
	}
	// Without a terminal, virsh cannot stop to ask for a password.
	if _, err := d.output(ctx, process.Command{
		Path: virsh, Args: []string{"--quiet", "--connect", uri, "uri"}, NoTerminal: true,
	}); err != nil {
		r.Message = "libvirt does not answer at " + uri + ": " + err.Error()
		r.Fix = "start libvirtd, and add your account to the group \"libvirt\""
		return r
	}
	h.libvirt = available
	r.Status = OK
	r.Message = "libvirt answers at " + uri
	return r
}

// checkProvider fails only when it is certain that no provider could work.
func checkProvider(h *host) Result {
	r := Result{ID: "provider"}
	// Virtual machines need the CPU feature; a Docker daemon, which may be
	// remote, is judged by whether it answers.
	vbox, hyperv, libvirt := h.virtualbox, h.hyperv, h.libvirt
	if h.virtOff {
		vbox, hyperv, libvirt = unavailable, unavailable, unavailable
	}
	var usable []string
	uncertain := false
	for _, p := range []struct {
		name string
		a    availability
	}{{"virtualbox", vbox}, {"docker", h.docker}, {"hyperv", hyperv}, {"libvirt", libvirt}} {
		switch p.a {
		case available:
			usable = append(usable, p.name)
		case unknown:
			uncertain = true
		}
	}
	switch {
	case len(usable) > 0:
		r.Status = OK
		r.Message = "usable providers: " + strings.Join(usable, ", ")
	case uncertain:
		r.Status = Warn
		r.Message = "could not confirm that any provider is usable"
		r.Fix = "see the virtualbox, docker-daemon, hyperv and libvirt checks"
	default:
		r.Status = Fail
		r.Message = "no usable provider"
		r.Fix = "set up VirtualBox, Docker, Hyper-V or, on Linux, libvirt (on Windows: \"vgo install virtualbox|docker|hyperv\")"
		if h.virtOff {
			r.Fix = "enable CPU virtualisation, then " + r.Fix
		}
	}
	return r
}

// existing returns the nearest part of path that exists.
func existing(path string) string {
	for {
		if _, err := os.Stat(path); err == nil {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			return path
		}
		path = parent
	}
}

func (d Doctor) checkDiskSpace() Result {
	r := Result{ID: "disk-space", Status: Skip}
	home, _, err := state.HomeDir(d.Platform)
	if err != nil {
		r.Message = "cannot find the home directory: " + err.Error()
		return r
	}
	free, err := d.Platform.DiskFree(existing(home))
	if err != nil {
		r.Message = "could not be checked: " + err.Error()
		return r
	}
	r.Message = fmt.Sprintf("%.1f GiB free at %s", float64(free)/(1<<30), home)
	if free < minFreeBytes {
		r.Status = Warn
		r.Message += " (less than 10 GiB)"
		r.Fix = "free some disk space, or point VGO_HOME at a larger disk"
		return r
	}
	r.Status = OK
	return r
}

// guard reports whether vgo may write to dir. source is what chose the
// directory, and variable is what would choose another.
func guard(id, dir, source, variable string) Result {
	r := Result{ID: id}
	where := dir
	if source != "default" {
		where += " (from " + source + ")"
	}
	in, err := state.Inspect(dir)
	switch {
	case err != nil:
		r.Status = Warn
		r.Message = fmt.Sprintf("could not inspect %s: %v", where, err)
		r.Fix = "check the permissions, or set " + variable + " to another directory"
		return r
	case !in.Writable():
		r.Status = Fail
		r.Fix = "set " + variable + " to a new or empty directory"
	default:
		r.Status = OK
	}
	if in.Resolved != in.Path {
		where += ", which resolves to " + in.Resolved
	}
	r.Message = where + " is " + in.Status.String()
	if !in.Writable() {
		r.Message += "; vgo will not write there"
	}
	return r
}

func (d Doctor) checkHomeDirectory() Result {
	dir, source, err := state.HomeDir(d.Platform)
	if err != nil {
		return Result{
			ID: "home-directory", Status: Warn,
			Message: "cannot find the home directory: " + err.Error(),
			Fix:     "set VGO_HOME",
		}
	}
	return guard("home-directory", dir, source, "VGO_HOME")
}

// workingDir returns VAGRANT_CWD, or else the working directory.
func (d Doctor) workingDir() (string, error) {
	cwd := d.Platform.Getenv("VAGRANT_CWD")
	if filepath.IsAbs(cwd) {
		return cwd, nil
	}
	wd, err := d.Platform.Getwd()
	if err != nil {
		return "", fmt.Errorf("find the working directory: %w", err)
	}
	return filepath.Join(wd, cwd), nil
}

func (d Doctor) checkProjectState() Result {
	r := Result{ID: "project-state", Status: Warn}
	name, source := state.DotfileName(d.Platform)
	dir := name
	if !filepath.IsAbs(dir) {
		cwd, err := d.workingDir()
		if err != nil {
			r.Message = "cannot find the working directory: " + err.Error()
			return r
		}
		if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
			r.Message = "the working directory " + cwd + " is not a directory"
			r.Fix = "check VAGRANT_CWD"
			return r
		}
		dir = filepath.Join(cwd, name)
	}
	return guard("project-state", dir, source, "VGO_DOTFILE_PATH")
}

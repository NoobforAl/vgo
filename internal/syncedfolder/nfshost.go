// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package syncedfolder

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/ui"
)

const (
	linux  = "linux"
	darwin = "darwin"

	exportsPath = "/etc/exports"
	// systemdUnit is the NFS server; Debian's nfs-kernel-server is another name
	// of it.
	systemdUnit = "nfs-server.service"
	exportsLock = "nfs-exports"
)

// nfsHost is the NFS server of this computer.
type nfsHost struct {
	o Options
	// root stands before every path; only tests set it.
	root string
}

func (h *nfsHost) path(name string) string { return filepath.Join(h.root, name) }

func exists(path string) bool {
	_, err := os.Stat(path) // #nosec G703 -- it only looks
	return err == nil
}

// program finds a program that may be in a directory only the superuser has on
// the path.
func (h *nfsHost) program(name string) (string, bool) {
	if found, err := h.o.Runner.LookPath(name); err == nil {
		return found, true
	}
	for _, dir := range []string{"/usr/sbin", "/sbin"} {
		if path := h.path(dir + "/" + name); exists(path) {
			return path, true
		}
	}
	return "", false
}

// server is the program that manages what is exported.
func (h *nfsHost) server() string {
	if h.o.Platform.OS == darwin {
		return "nfsd"
	}
	return "exportfs" //nolint:misspell // the name of the program
}

// usable says why this computer cannot export directories, or nil.
func (h *nfsHost) usable() error {
	no := func(reason string) error { return ErrNFSNotSupported.With("reason", reason) }
	switch h.o.Platform.OS {
	case linux, darwin:
	case "windows":
		return no("Windows has no NFS server vgo can use, as with Vagrant.\n" +
			"Use the type \"virtualbox\", \"smb\" or \"rsync\".")
	default:
		return no("vgo can set NFS up on Linux and macOS only.")
	}
	if _, ok := h.program(h.server()); !ok {
		return no(fmt.Sprintf("the program %q is not installed on this computer. Install the NFS server\n"+
			"(nfs-kernel-server on Debian and Ubuntu, nfs-utils elsewhere).", h.server()))
	}
	if admin, err := h.admin(); err != nil {
		return err
	} else if _, err := h.o.Runner.LookPath("sudo"); err != nil && !admin {
		return no("changing what this computer exports needs sudo, which is not installed.")
	}
	return nil
}

func (h *nfsHost) admin() (bool, error) {
	admin, err := h.o.Platform.IsAdmin()
	if err != nil {
		return false, fmt.Errorf("find out whether vgo runs as root: %w", err)
	}
	return admin, nil
}

// elevated runs a program as root. sudo asks for a password on the terminal, not
// on the input, so it must keep the terminal.
func (h *nfsHost) elevated(ctx context.Context, input, program string, args ...string) (process.Result, error) {
	admin, err := h.admin()
	if err != nil {
		return process.Result{}, err
	}
	c := process.Command{Path: program, Args: args, Stdin: strings.NewReader(input)}
	if !admin {
		sudo, lookErr := h.o.Runner.LookPath("sudo")
		if lookErr != nil {
			return process.Result{}, ErrNFSNotSupported.With("reason", "sudo is not installed").Wrap(lookErr)
		}
		c.Path, c.Args = sudo, append([]string{program}, args...)
	}
	result, err := h.o.Runner.Run(ctx, c)
	if err != nil {
		return result, fmt.Errorf("run %s: %w", program, err)
	}
	return result, nil
}

// must is elevated for a program that has to end well.
func (h *nfsHost) must(ctx context.Context, input, program string, args ...string) error {
	result, err := h.elevated(ctx, input, program, args...)
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return ErrExports.With("command", strings.Join(append([]string{program}, args...), " ")).With("output", output(result))
	}
	return nil
}

func output(r process.Result) string {
	return strings.TrimSpace(strings.TrimSpace(string(r.Stderr)) + "\n" + strings.TrimSpace(string(r.Stdout)))
}

// read returns the exports file, or "" when there is none.
func (h *nfsHost) read(ctx context.Context, u ui.UI) (string, error) {
	data, err := os.ReadFile(h.path(exportsPath)) // #nosec G703 -- a fixed path
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", nil
	case errors.Is(err, fs.ErrPermission):
		u.Info("Reading " + exportsPath + ", which needs administrator rights. sudo may ask for your password.")
		result, readErr := h.elevated(ctx, "", "cat", h.path(exportsPath))
		if readErr != nil {
			return "", readErr
		}
		if result.ExitCode != 0 {
			return "", ErrExports.With("command", "cat "+exportsPath).With("output", output(result))
		}
		return string(result.Stdout), nil
	case err != nil:
		return "", fmt.Errorf("read %s: %w", exportsPath, err)
	}
	return string(data), nil
}

func (h *nfsHost) writable() bool {
	f, err := os.OpenFile(h.path(exportsPath), os.O_WRONLY, 0) // #nosec G703 -- a fixed path
	if err != nil {
		return false
	}
	return f.Close() == nil
}

// write replaces the contents of the exports file, which keeps its owner and
// mode. They reach sudo on its input, so no file is left that others could
// change on the way.
func (h *nfsHost) write(ctx context.Context, content string) error {
	file := h.path(exportsPath)
	if h.writable() {
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil { // #nosec G306 G703 -- everybody may read this file, and its path is fixed
			return ErrExports.With("command", "write "+exportsPath).With("output", err.Error()).Wrap(err)
		}
		return nil
	}
	return h.must(ctx, content, "tee", file)
}

// manager is how the server is asked for its state and started.
func (h *nfsHost) manager() (status, start []string) {
	if h.o.Platform.OS == darwin {
		return []string{"nfsd", "status"}, []string{"nfsd", "restart"}
	}
	if exists(h.path("/run/systemd/system")) {
		return []string{"systemctl", "is-active", "--quiet", systemdUnit}, []string{"systemctl", "start", systemdUnit}
	}
	for _, pattern := range []string{"/etc/init.d/*nfs*server*", "/etc/init.d/nfs"} {
		// The pattern is a good one.
		if found, err := filepath.Glob(h.path(pattern)); err == nil && len(found) > 0 {
			return []string{found[0], "status"}, []string{found[0], "start"}
		}
	}
	return nil, nil
}

var servingThreads = regexp.MustCompile(`(?m)^th [1-9]`)

func (h *nfsHost) running(ctx context.Context) (bool, error) {
	// The kernel of Linux says how many threads serve, also where nothing manages
	// services.
	if data, err := os.ReadFile(h.path("/proc/net/rpc/nfsd")); err == nil && servingThreads.Match(data) { // #nosec G703 -- a fixed path
		return true, nil
	}
	status, _ := h.manager()
	if status == nil {
		return false, nil
	}
	path := status[0]
	if h.o.Platform.OS == darwin {
		path, _ = h.program("nfsd")
	}
	result, err := h.o.Runner.Run(ctx, process.Command{Path: path, Args: status[1:]})
	if err != nil {
		return false, fmt.Errorf("ask whether the NFS server runs: %w", err)
	}
	return result.ExitCode == 0, nil
}

// reload is the command that makes a running server read the exports again.
func (h *nfsHost) reload() []string {
	program, _ := h.program(h.server())
	if h.o.Platform.OS == darwin {
		return []string{program, "update"}
	}
	return []string{program, "-ra"}
}

// checkExports has macOS look at the exports file.
func (h *nfsHost) checkExports(ctx context.Context) (string, error) {
	if h.o.Platform.OS != darwin || !exists(h.path(exportsPath)) {
		return "", nil
	}
	program, _ := h.program("nfsd")
	result, err := h.o.Runner.Run(ctx, process.Command{Path: program, Args: []string{"checkexports"}})
	if err != nil {
		return "", fmt.Errorf("check the exports: %w", err)
	}
	if result.ExitCode != 0 {
		return output(result) + " ", nil
	}
	return "", nil
}

// isServed asks the table of the server whether the exports are in force. known is
// false where there is none to read.
func (h *nfsHost) isServed(exports []nfsExport, clients []netip.Addr) (ok, known bool) {
	if h.o.Platform.OS == darwin {
		return true, true
	}
	data, err := os.ReadFile(h.path("/var/lib/nfs/etab")) // #nosec G703 -- a fixed path
	if err != nil {
		return false, false
	}
	return served(string(data), exports, clients), true
}

// lock keeps two runs of vgo from changing the file at once, which also keeps
// two questions of sudo apart.
func (h *nfsHost) lock(ctx context.Context) (func() error, error) {
	if h.o.Home == nil {
		return nil, errors.New("nfs synced folders: the state directory of vgo is not known")
	}
	lock, err := h.o.Home.Lock(ctx, exportsLock)
	if err != nil {
		return nil, fmt.Errorf("wait for another run of vgo to change the NFS exports: %w", err)
	}
	return lock.Unlock, nil
}

// announce says what is about to be done, before sudo asks for a password.
func (h *nfsHost) announce(u ui.UI, what, lines string, commands ...[]string) {
	u.Info(what + " This needs administrator rights,\n" +
		"so sudo may ask for your password. Nothing else in the file is changed:")
	u.Detail(strings.TrimRight(lines, "\n"))
	for _, c := range commands {
		if c != nil {
			u.Detail("Then vgo runs: " + strings.Join(c, " "))
		}
	}
}

// export makes this computer serve the exports to the addresses, as the block of
// the machine in /etc/exports. stale says which other blocks of vgo go.
func (h *nfsHost) export(ctx context.Context, u ui.UI, key blockKey, lines []string,
	exports []nfsExport, clients []netip.Addr, stale func(blockKey) bool,
) (err error) {
	unlock, err := h.lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	if said, checkErr := h.checkExports(ctx); checkErr != nil || said != "" {
		if checkErr != nil {
			return checkErr
		}
		return ErrBadExports.With("output", said)
	}
	before, err := h.read(ctx, u)
	if err != nil {
		return err
	}
	text, found := block(key, lines), false
	after, err := editBlocks(before, func(k blockKey, old string) string {
		switch {
		case k == key && !found:
			found = true
			return text
		case k == key || stale(k):
			return ""
		}
		return old
	})
	if err != nil {
		return err
	}
	if !found {
		after = appendBlock(after, text)
	}

	running, err := h.running(ctx)
	if err != nil {
		return err
	}
	ok, known := h.isServed(exports, clients)
	if before == after && running && ok && known {
		return nil
	}
	_, next := h.manager()
	if running {
		next = h.reload()
	} else if next == nil {
		return ErrNFSServer.With("command", "none, vgo does not know how to start it here").With("output", "")
	}
	h.announce(u, "Preparing to edit "+exportsPath+".", text, next)
	if before != after {
		if err := h.write(ctx, after); err != nil {
			return err
		}
	}
	failure := h.apply(ctx, u, next, exports, clients)
	if failure == nil || before == after {
		return failure
	}
	// The old state comes back also when the user interrupts.
	back := context.WithoutCancel(ctx)
	undo := h.write(back, before)
	if undo == nil && running {
		undo = h.must(back, "", next[0], next[1:]...)
	}
	if undo != nil {
		u.Error("vgo could not take its lines out of " + exportsPath + " again: " + undo.Error())
	}
	return failure
}

// apply has the server read the file and checks that it serves the exports.
func (h *nfsHost) apply(ctx context.Context, u ui.UI, command []string, exports []nfsExport, clients []netip.Addr) error {
	said, err := h.checkExports(ctx)
	if err != nil {
		return err
	}
	if said != "" {
		return ErrExports.With("command", "nfsd checkexports").With("output", said)
	}
	result, err := h.elevated(ctx, "", command[0], command[1:]...)
	if err != nil {
		return err
	}
	// Some start scripts report success without a server.
	if up, err := h.running(ctx); err != nil {
		return err
	} else if !up {
		return ErrNFSServer.With("command", strings.Join(command, " ")).With("output", output(result))
	}
	ok, known := h.isServed(exports, clients)
	switch {
	case result.ExitCode != 0 && known && ok && h.o.Platform.OS == linux:
		// Another line of the file is not good, but those of vgo are.
		u.Warn("The NFS server complains, but not about vgo's exports:\n" + output(result))
	case result.ExitCode != 0 || known && !ok:
		return ErrExports.With("command", strings.Join(command, " ")).
			With("output", output(result)+"\n(exit status "+strconv.Itoa(result.ExitCode)+")")
	}
	return nil
}

// remove takes blocks out of /etc/exports.
func (h *nfsHost) remove(ctx context.Context, u ui.UI, goes func(blockKey) bool) (err error) {
	unlock, err := h.lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	content, err := h.read(ctx, u)
	if err != nil {
		return err
	}
	var dropped strings.Builder
	after, err := editBlocks(content, func(k blockKey, old string) string {
		if !goes(k) {
			return old
		}
		dropped.WriteString(old)
		return ""
	})
	if err != nil || after == content {
		return err
	}
	running, err := h.running(ctx)
	if err != nil {
		return err
	}
	var next []string
	if running {
		next = h.reload()
	}
	h.announce(u, "Pruning NFS exports: these lines go out of "+exportsPath+".", dropped.String(), next)
	if err := h.write(ctx, after); err != nil {
		return err
	}
	if next == nil {
		return nil
	}
	if err := h.must(ctx, "", next[0], next[1:]...); err != nil {
		u.Warn("The lines are gone, but the NFS server complained: " + err.Error())
	}
	return nil
}

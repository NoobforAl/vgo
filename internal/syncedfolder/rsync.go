// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package syncedfolder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/version"
)

// rememberFile is the file of a machine's data that lists the rsync folders of
// its last boot, which "rsync" and "rsync-auto" copy.
const rememberFile = "synced_folders"

// RsyncFolder is one folder of the type "rsync" with its settings.
type RsyncFolder struct {
	ID        string `json:"id"`
	HostPath  string `json:"hostpath"` // absolute
	GuestPath string `json:"guestpath"`
	// Auto says that "rsync-auto" watches the folder.
	Auto    bool     `json:"auto"`
	Exclude []string `json:"exclude"` // besides the state directories
	Args    []string `json:"args"`    // null: the default arguments
	Owner   string   `json:"owner"`   // empty: the login user
	Group   string   `json:"group"`   // empty: the login user
	// Chown gives the files to Owner and Group after the copy (rsync__chown).
	Chown bool `json:"chown"`
	// Ownership has rsync itself give them away (rsync__rsync_ownership).
	Ownership bool   `json:"rsync_ownership"`
	RsyncPath string `json:"rsync_path"` // the rsync of the guest
	Verbose   bool   `json:"verbose"`
}

func rsyncFolder(f folder) RsyncFolder {
	s := &f.set
	out := RsyncFolder{
		ID: f.id(), HostPath: f.host, GuestPath: f.guest(), Auto: s.RsyncAuto.Or(true),
		Exclude: slices.Clone(s.RsyncExclude.V), Owner: s.Owner.V, Group: s.Group.V,
		Chown: s.RsyncChown.Or(true), Ownership: s.RsyncOwnership.V, RsyncPath: s.RsyncPath.V,
		Verbose: s.RsyncVerbose.State != config.Unset,
	}
	if args, ok := s.RsyncArgs.Get(); ok {
		out.Args = append([]string{}, args...)
	}
	return out
}

// Configured returns the rsync folders the configuration names now.
func Configured(o Options, m core.MachineContext) ([]RsyncFolder, error) {
	only := newManager(o)
	only.builtInOnly = true
	folders, err := only.ready(m, false)
	if err != nil {
		return nil, err
	}
	var out []RsyncFolder
	for _, f := range folders {
		if f.kind == TypeRsync {
			out = append(out, rsyncFolder(f))
		}
	}
	return out, nil
}

type remembered struct {
	Rsync []RsyncFolder `json:"rsync"`
}

func remember(m core.MachineContext, folders []RsyncFolder) error {
	if len(folders) == 0 {
		return m.Data().RemoveFile(rememberFile) //nolint:wrapcheck // already names the file
	}
	data, err := json.Marshal(remembered{folders})
	if err != nil {
		return fmt.Errorf("remember the synced folders: %w", err)
	}
	return m.Data().WriteFile(rememberFile, data) //nolint:wrapcheck // already names the file
}

// Remembered returns the rsync folders of the last boot of the machine.
func Remembered(m core.MachineContext) ([]RsyncFolder, error) {
	data, err := m.Data().ReadFile(rememberFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the machine
	}
	var stored remembered
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("read the synced folders of machine %q: %w", m.Name(), err)
	}
	return stored.Rsync, nil
}

// Rsync copies folders into machines with the rsync program of the host.
type Rsync struct {
	o Options

	mu      sync.Mutex
	version *string // of the host's rsync, once asked
}

// NewRsync returns an Rsync.
func NewRsync(o Options) *Rsync { return &Rsync{o: o} }

const (
	// protectVersion is the first rsync that can send paths past the shell of
	// the guest (--protect-args).
	protectVersion = "3.0.0"
	// chownVersion is the first rsync with --chown.
	chownVersion = "3.1.0"
)

// Sync copies one folder into the machine.
func (r *Rsync) Sync(ctx context.Context, t core.FolderTarget, f RsyncFolder) error {
	program, err := r.o.Runner.LookPath("rsync")
	if err != nil {
		return ErrRsyncNotFound.Wrap(err)
	}
	preparer, ok := t.Guest.(core.RsyncPreparer)
	if !ok {
		return ErrGuest.With("guest", t.Guest.Name()).With("what", "rsync synced folders")
	}
	if err = checkTarget(t.SSH, f); err != nil {
		return err
	}
	if err = preparer.PrepareRsync(ctx, t.Communicator, f.GuestPath); err != nil {
		return err //nolint:wrapcheck // the guest says what failed
	}
	local, err := r.localVersion(ctx, program)
	if err != nil {
		return err
	}
	source, err := r.sourcePath(ctx, program, f.HostPath)
	if err != nil {
		return err
	}
	root := t.Machine.ProjectDir()
	excludes := r.excludes(f)
	byRsync, err := r.ownershipByRsync(ctx, t, f, local)
	if err != nil {
		return err
	}
	args := r.arguments(t, f, source, excludes, byRsync, local)

	ui := t.Machine.UI()
	ui.Info("Rsyncing folder: " + source + " => " + f.GuestPath)
	if len(f.Exclude) > 0 {
		ui.Info(fmt.Sprintf("  - Exclude: %q", excludes))
	}
	if len(t.SSH.PrivateKeyPaths) == 0 {
		ui.Warn("The machine is configured to use password-based authentication. vgo\n" +
			"cannot enter the password for rsync, so ssh may ask you for it.")
	}

	command := process.Command{
		Path: program, Args: args, Dir: root, Env: r.environment(),
		// Without a key ssh asks on the terminal, so it must stay reachable.
		Shield: len(t.SSH.PrivateKeyPaths) > 0,
	}
	var said bytes.Buffer
	flush := func() {}
	if f.Verbose {
		ui.Info("Showing rsync output...")
		var mu sync.Mutex
		out := &lineWriter{mu: &mu, say: func(line string) { ui.Info("rsync[stdout] -> " + line) }}
		errOut := &lineWriter{mu: &mu, say: func(line string) { ui.Info("rsync[stderr] -> " + line) }}
		command.Stdout, command.Stderr = out, io.MultiWriter(errOut, &said)
		flush = func() {
			out.flush()
			errOut.flush()
		}
	}
	result, err := r.o.Runner.Run(ctx, command)
	flush()
	if err != nil {
		return fmt.Errorf("run rsync: %w", err)
	}
	if result.ExitCode != 0 {
		quoted := []string{strconv.Quote("rsync")}
		for _, a := range args {
			quoted = append(quoted, strconv.Quote(a))
		}
		return ErrRsync.With("hostpath", source).With("guestpath", f.GuestPath).
			With("command", strings.Join(quoted, " ")).
			With("stderr", strings.TrimSpace(string(result.Stderr)+said.String()))
	}
	if byRsync || !f.Chown {
		return nil
	}
	return chown(ctx, t, f, source)
}

// checkTarget keeps what comes from the provider and the settings from being
// read as options by rsync or ssh.
func checkTarget(info *core.SSHInfo, f RsyncFolder) error {
	invalid := func(reason string) error {
		return ErrInvalid.With("folder", strconv.Quote(f.ID)).With("reason", reason)
	}
	if info == nil {
		return invalid("it is not known how to reach the machine with SSH")
	}
	for _, value := range []string{info.Username, info.Host} {
		if value == "" || strings.HasPrefix(value, "-") || hasControl(value) || strings.ContainsAny(value, " @/") {
			return invalid(fmt.Sprintf("%q is not a user name or host rsync can use", value))
		}
	}
	if !strings.HasPrefix(f.GuestPath, "/") {
		return invalid("the guest path must start with \"/\"")
	}
	return nil
}

func (r *Rsync) localVersion(ctx context.Context, program string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.version != nil {
		return *r.version, nil
	}
	result, err := r.o.Runner.Run(ctx, process.Command{Path: program, Args: []string{"--version"}})
	if err != nil {
		return "", fmt.Errorf("ask rsync for its version: %w", err)
	}
	found := rsyncVersion(string(result.Stdout))
	r.version = &found
	return found, nil
}

// rsyncVersion finds the version in the output of "rsync --version", or "".
// openrsync names the version it stands in for on a second line.
func rsyncVersion(output string) string {
	for line := range strings.Lines(output) {
		words := strings.Fields(line)
		for i := 0; i+1 < len(words); i++ {
			if words[i] == "version" && (i == 0 || i == 1 && words[0] == "rsync") {
				return strings.TrimPrefix(words[i+1], "v")
			}
		}
	}
	return ""
}

// atLeast reports whether found is a version and not older than minimum.
func atLeast(found, minimum string) bool {
	v, err := version.Parse(found)
	least, minErr := version.Parse(minimum)
	return found != "" && err == nil && minErr == nil && v.Compare(least) >= 0
}

// ownershipByRsync says whether rsync__rsync_ownership can be carried out.
func (r *Rsync) ownershipByRsync(ctx context.Context, t core.FolderTarget, f RsyncFolder, local string) (bool, error) {
	if !f.Ownership || !atLeast(local, chownVersion) {
		return false, nil
	}
	var out bytes.Buffer
	line := remoteRsync(t, f) + " --version"
	status, err := t.Communicator.Execute(ctx, core.GuestCommand{Line: line, Stdout: &out})
	if err != nil {
		return false, err //nolint:wrapcheck // the communicator says what failed
	}
	found := rsyncVersion(out.String())
	return status == 0 && (found == "" || atLeast(found, chownVersion)), nil
}

// remoteRsync is the command line of rsync in the guest.
func remoteRsync(t core.FolderTarget, f RsyncFolder) string {
	if f.RsyncPath != "" {
		return f.RsyncPath
	}
	if remote, ok := t.Guest.(core.RsyncRemote); ok {
		return remote.RsyncCommand()
	}
	return "sudo rsync"
}

// excludes lists what is not copied: the state directories, which hold private
// keys, and what the folder names.
func (r *Rsync) excludes(f RsyncFolder) []string {
	dotfile, _ := state.DotfileName(r.o.Platform)
	out := []string{state.DefaultDotfileName + "/", ".vagrant/"}
	for _, e := range append([]string{filepath.Base(dotfile) + "/"}, f.Exclude...) {
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out
}

func (r *Rsync) arguments(t core.FolderTarget, f RsyncFolder, source string, excludes []string,
	byRsync bool, local string,
) []string {
	args := slices.Clone(f.Args)
	if f.Args == nil {
		args = []string{"--verbose", "--archive", "--delete", "-z", "--copy-links"}
	}
	has := func(names ...string) bool {
		return slices.ContainsFunc(args, func(a string) bool { return slices.Contains(names, a) })
	}
	// Windows has no modes to copy.
	if r.o.Platform.OS == "windows" &&
		!slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--chmod=") }) {
		args = append(args, "--chmod=ugo=rwX")
		if has("--archive", "-a") {
			args = append(args, "--no-perms")
		}
	}
	owner, group := owners(t, f)
	if byRsync {
		args = append(args, "--chown="+owner+":"+group)
	} else {
		if !has("--owner", "-o") {
			args = append(args, "--no-owner")
		}
		if !has("--group", "-g") {
			args = append(args, "--no-group")
		}
	}
	args = append(args, "--rsync-path", remoteRsync(t, f))
	guest := f.GuestPath
	// Vagrant quotes the path for the shell of the guest, which rsync 3.2.4
	// and later then quote again. Asking rsync to keep the path away from the
	// shell is right for every version that can.
	if atLeast(local, protectVersion) {
		args = append(args, "--protect-args")
	} else {
		guest = quote(guest)
	}
	args = append(args, "-e", r.remoteShell(t))
	for _, e := range excludes {
		args = append(args, "--exclude", e)
	}
	host := t.SSH.Host
	if ip := net.ParseIP(host); ip != nil && strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return append(args, source, t.SSH.Username+"@"+host+":"+guest)
}

func owners(t core.FolderTarget, f RsyncFolder) (owner, group string) {
	owner, group = f.Owner, f.Group
	if owner == "" {
		owner = t.SSH.Username
	}
	if group == "" {
		group = t.SSH.Username
	}
	return owner, group
}

// remoteShell is the ssh command rsync runs, as one string that rsync splits.
func (r *Rsync) remoteShell(t core.FolderTarget) string {
	cfg := &t.Machine.Config().SSH
	words := []string{"ssh", "-p", strconv.Itoa(t.SSH.Port), "-o", "LogLevel=FATAL"}
	option := func(o string) { words = append(words, "-o", o) }
	if cfg.ProxyCommand.V != "" {
		option("ProxyCommand=" + cfg.ProxyCommand.V)
	}
	if cfg.Config.V != "" {
		words = append(words, "-F", cfg.Config.V)
	}
	words = append(words, cfg.ExtraArgs.V...)
	if cfg.KeysOnly.V {
		option("IdentitiesOnly=yes")
	}
	if v := cfg.VerifyHostKey.V; v == "" || v == "never" {
		option("StrictHostKeyChecking=no")
		option("UserKnownHostsFile=/dev/null")
	}
	for _, key := range t.SSH.PrivateKeyPaths {
		if r.o.Platform.OS == "windows" {
			key = strings.ReplaceAll(key, `\`, "/")
		}
		// "-i" would have ssh expand a "%" in the path.
		if strings.Contains(key, "%") {
			option(`IdentityFile="` + strings.ReplaceAll(key, "%", "%%") + `"`)
			continue
		}
		words = append(words, "-i", key)
	}
	for i, w := range words {
		words[i] = rsyncWord(w)
	}
	return strings.Join(words, " ")
}

// rsyncWord keeps s one word of the -e option. rsync knows both kinds of
// quotes, and takes a doubled quote inside them as the quote itself.
func rsyncWord(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// quote makes s one word of a POSIX shell.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// sourcePath is the host path as rsync wants it. It ends in "/", so that the
// contents of the directory are copied and not the directory. rsync for Windows
// takes paths in the form of Cygwin or MSYS.
func (r *Rsync) sourcePath(ctx context.Context, program, host string) (string, error) {
	if r.o.Platform.OS == "windows" {
		converted, err := r.cygpath(ctx, program, host)
		if err != nil {
			return "", err
		}
		host = converted
	}
	if !strings.HasSuffix(host, "/") {
		host += "/"
	}
	return host, nil
}

func (r *Rsync) cygpath(ctx context.Context, program, host string) (string, error) {
	// The cygpath beside rsync knows the paths that rsync knows.
	converter, err := r.o.Runner.LookPath(filepath.Join(filepath.Dir(program), "cygpath"))
	if err != nil {
		converter, err = r.o.Runner.LookPath("cygpath")
	}
	if err != nil {
		return cygdrive(host), nil //nolint:nilerr // Vagrant's form without cygpath
	}
	result, err := r.o.Runner.Run(ctx, process.Command{Path: converter, Args: []string{"-u", "-a", host}})
	if err != nil {
		return "", fmt.Errorf("convert the path for rsync: %w", err)
	}
	out := strings.TrimRight(string(result.Stdout), "\r\n")
	if result.ExitCode != 0 || out == "" {
		return "", ErrHostPath.With("path", host)
	}
	return out, nil
}

// cygdrive turns "C:\a" into "/cygdrive/c/a".
func cygdrive(host string) string {
	host = strings.ReplaceAll(host, `\`, "/")
	if len(host) >= 2 && host[1] == ':' {
		return path.Join("/cygdrive", strings.ToLower(host[:1]), host[2:])
	}
	return host
}

// environment keeps the Cygwin and MSYS runtimes from expanding "*" in the
// arguments, such as those of --exclude, against the files of the project.
func (r *Rsync) environment() []string {
	if r.o.Platform.OS != "windows" {
		return nil
	}
	var out []string
	for _, name := range []string{"CYGWIN", "MSYS"} {
		out = append(out, name+"="+strings.TrimSpace(r.o.Platform.Getenv(name)+" noglob"))
	}
	return out
}

// chown gives the copied files to the owner of the folder, leaving out what was
// not copied.
func chown(ctx context.Context, t core.FolderTarget, f RsyncFolder, source string) error {
	c := t.Communicator
	if remote, ok := t.Guest.(core.RsyncRemote); ok {
		if c = remote.RsyncOwner(c); c == nil {
			return nil
		}
	}
	owner, group := owners(t, f)
	words := []string{"find", quote(f.GuestPath)}
	for _, e := range f.Exclude {
		words = append(words, "-path", quote(path.Join(f.GuestPath, strings.TrimPrefix(e, "/"))), "-prune", "-o")
	}
	words = append(words, "'!'", "-type", "l", "-a", "'('", "!", "-user", quote(owner), "-o",
		"!", "-group", quote(group), "')'", "-exec", "chown", quote(owner+":"+group), "'{}'", "+")
	var said bytes.Buffer
	status, err := c.Execute(ctx, core.GuestCommand{Line: strings.Join(words, " "), Sudo: true, Stderr: &said})
	failed := ErrRsyncPost.With("hostpath", source).With("guestpath", f.GuestPath)
	if err != nil {
		return failed.With("message", "the command could not be run").Wrap(err)
	}
	if status != 0 {
		return failed.With("message", strings.TrimSpace(said.String()))
	}
	return nil
}

// lineWriter says what is written to it one line at a time.
type lineWriter struct {
	mu   *sync.Mutex
	say  func(string)
	held []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.held = append(w.held, p...)
	for {
		line, rest, found := bytes.Cut(w.held, []byte("\n"))
		if !found {
			return len(p), nil
		}
		w.say(strings.TrimRight(string(line), "\r"))
		w.held = rest
	}
}

func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.held) > 0 {
		w.say(strings.TrimRight(string(w.held), "\r"))
		w.held = nil
	}
}

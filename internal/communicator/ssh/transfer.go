// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

// Vagrant copies with SCP. vgo sends the bytes through "cat" over a session
// channel, which needs no program in the guest beyond a POSIX shell.

package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/keys"
)

// shellQuote makes s one word of a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// remoteQuote is shellQuote that lets a leading ~ stand for the home directory.
func remoteQuote(p string) string {
	switch {
	case p == "~":
		return `"$HOME"`
	case strings.HasPrefix(p, "~/"):
		return `"$HOME"/` + shellQuote(p[2:])
	default:
		return shellQuote(p)
	}
}

// raw runs a line of a POSIX shell with no login shell around it, so that the
// streams carry only data. The SSH user's own shell, which starts it, may be
// another one, such as the csh of a BSD, so all it sees is one quoted word.
func (c *Communicator) raw(ctx context.Context, line string, input io.Reader, stdout io.Writer) (status int, stderr string, err error) {
	conn, err := c.client(ctx)
	if err != nil {
		return 0, "", err
	}
	answered := untilAnswered(ctx, conn)
	defer func() { err = answered(err) }()
	s, err := conn.openSession()
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = s.channel.Close() }()
	ok, err := s.request("exec", execRequest{Command: "sh -c " + shellQuote(line)})
	if err != nil {
		return 0, "", err
	}
	if !ok {
		return 0, "", ErrChannel.With("what", "to run a command")
	}
	_ = answered(nil) // wait watches ctx itself
	said := &tail{limit: 4096}
	ended, err := c.wait(ctx, conn, s, input, orDiscard(stdout), said)
	return ended.status, strings.TrimSpace(said.String()), err
}

func transferError(from, to, reason string) error {
	if strings.Contains(reason, "Permission denied") {
		return ErrPermissionDenied.With("from", from).With("to", to)
	}
	return ErrTransfer.With("from", from).With("to", to).With("reason", reason)
}

// makeDirectory creates a directory in the machine.
func (c *Communicator) makeDirectory(ctx context.Context, from, to string) error {
	status, stderr, err := c.raw(ctx, "mkdir -p -- "+remoteQuote(to), nil, nil)
	if err != nil {
		return err
	}
	if status != 0 {
		return transferError(from, to, stderr)
	}
	return nil
}

// Upload copies a file or a directory into the machine, with Vagrant's rules: a
// directory goes into "to" under its own name, unless "from" ends in "/.",
// which copies its contents. Parent directories are made.
func (c *Communicator) Upload(ctx context.Context, from, to string) error {
	info, err := os.Stat(from)
	if err != nil {
		return transferError(from, to, err.Error())
	}
	if !info.IsDir() {
		if strings.HasSuffix(to, "/") {
			to += filepath.Base(from)
		}
		return c.uploadFile(ctx, from, to)
	}
	contents := from == "." || strings.HasSuffix(filepath.ToSlash(from), "/.")
	if !contents {
		absolute, err := filepath.Abs(from)
		if err != nil {
			return transferError(from, to, err.Error())
		}
		to = path.Join(to, filepath.Base(absolute))
	}
	return c.uploadDirectory(ctx, filepath.Clean(from), to, nil)
}

// uploadDirectory follows links, as Vagrant does, but not into a directory that
// is being copied already.
func (c *Communicator) uploadDirectory(ctx context.Context, from, to string, above []fs.FileInfo) error {
	self, err := os.Stat(from)
	if err != nil {
		return transferError(from, to, err.Error())
	}
	if slices.ContainsFunc(above, func(a fs.FileInfo) bool { return os.SameFile(a, self) }) {
		return transferError(from, to, "the directory contains a link to itself")
	}
	above = append(above, self)
	if err = c.makeDirectory(ctx, from, to); err != nil {
		return err
	}
	entries, err := os.ReadDir(from)
	if err != nil {
		return transferError(from, to, err.Error())
	}
	for _, entry := range entries {
		source, target := filepath.Join(from, entry.Name()), path.Join(to, entry.Name())
		info, err := os.Stat(source)
		if err != nil {
			return transferError(source, target, err.Error())
		}
		switch {
		case info.IsDir():
			err = c.uploadDirectory(ctx, source, target, above)
		case info.Mode().IsRegular():
			err = c.uploadFile(ctx, source, target)
		default:
			err = transferError(source, target, "it is not a file or a directory")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *Communicator) uploadFile(ctx context.Context, from, to string) (err error) {
	f, err := os.Open(from)
	if err != nil {
		return transferError(from, to, err.Error())
	}
	defer func() {
		if closeErr := f.Close(); err == nil && closeErr != nil {
			err = transferError(from, to, closeErr.Error())
		}
	}()
	// An existing directory receives the file. The count of bytes that arrived
	// is printed last.
	line := "t=" + remoteQuote(to) + `; if [ -d "$t" ]; then t="$t"/` + shellQuote(filepath.Base(from)) + "; fi; " +
		`mkdir -p -- "$(dirname -- "$t")" && cat > "$t" && wc -c < "$t"`
	counted := &counter{}
	var out bytes.Buffer
	status, stderr, err := c.raw(ctx, line, io.TeeReader(f, counted), &out)
	if err != nil {
		return err
	}
	if status != 0 {
		return transferError(from, to, stderr)
	}
	words := strings.Fields(out.String())
	if len(words) == 0 {
		return transferError(from, to, "the machine did not say how much arrived")
	}
	if got, err := strconv.ParseInt(words[len(words)-1], 10, 64); err != nil || got != counted.n {
		return transferError(from, to, fmt.Sprintf("%s of %d bytes arrived", words[len(words)-1], counted.n))
	}
	return nil
}

// counter counts the bytes written to it.
type counter struct{ n int64 }

func (c *counter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

// Download copies a file of the machine to this computer. If "to" is a
// directory the file goes into it. A failed download leaves "to" as it was.
// The new file is readable by its owner only, for it may hold a secret.
func (c *Communicator) Download(ctx context.Context, from, to string) (err error) {
	if info, statErr := os.Stat(to); statErr == nil && info.IsDir() {
		to = filepath.Join(to, path.Base(from))
	}
	tmp, err := os.CreateTemp(filepath.Dir(to), "."+filepath.Base(to)+".tmp-*")
	if err != nil {
		return transferError(from, to, err.Error())
	}
	closed := false
	defer func() {
		if err == nil {
			return
		}
		if !closed {
			err = errors.Join(err, tmp.Close())
		}
		if removeErr := os.Remove(tmp.Name()); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()

	// The marker skips what a shell may print when it starts.
	quoted := remoteQuote(from)
	line := "if [ -d " + quoted + " ]; then echo 'it is a directory' >&2; exit 1; fi; " +
		printMark(beginTail) + " && cat < " + quoted
	out := &markedWriter{out: tmp, begin: markHead + beginTail}
	status, stderr, err := c.raw(ctx, line, nil, out)
	if err != nil {
		return err
	}
	switch {
	case status != 0:
		return transferError(from, to, stderr)
	case !out.found:
		return transferError(from, to, "the machine sent nothing")
	case out.err != nil:
		return transferError(from, to, out.err.Error())
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return transferError(from, to, err.Error())
	}
	return keys.Rename(tmp.Name(), to)
}

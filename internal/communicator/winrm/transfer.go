// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

// Vagrant copies over WinRM with the winrm-fs gem. The library vgo uses has no
// copying, so the bytes go as base64 on the standard input, or output, of one
// PowerShell script, which checks them with their SHA-256.

package winrm

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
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

// uploadScript writes what arrives on standard input. A line is one of
//
//	R<path>         where to copy to
//	D<path>         a directory to make below it
//	F<path> <name>  a file below it; with no path, the place itself, or <name>
//	                in it when it is a directory
//	+<data>         a part of the file
//	E<sha256>       the end of the file
//	.               the end
//
// with paths, names and data in base64.
const uploadScript = `$ErrorActionPreference = 'Stop'
$stream = $null
$root = $null
$target = $null
$count = 0
$ended = $false
function Get-VgoText($s) { [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($s)) }
try {
  while ($null -ne ($line = [Console]::In.ReadLine())) {
    if ($line.Length -eq 0) { continue }
    $kind = $line.Substring(0, 1)
    $rest = $line.Substring(1)
    if ($kind -ceq '+') {
      $bytes = [Convert]::FromBase64String($rest)
      $stream.Write($bytes, 0, $bytes.Length)
    } elseif ($kind -ceq 'R') {
      $root = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath((Get-VgoText $rest))
    } elseif ($kind -ceq 'D') {
      $below = Get-VgoText $rest
      $directory = $root
      if ($below) { $directory = Join-Path $root $below }
      [void][IO.Directory]::CreateDirectory($directory)
    } elseif ($kind -ceq 'F') {
      $parts = $rest.Split(' ')
      $below = Get-VgoText $parts[0]
      $target = $root
      if ($below) { $target = Join-Path $root $below }
      elseif ([IO.Directory]::Exists($root)) { $target = Join-Path $root (Get-VgoText $parts[1]) }
      [void][IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($target))
      $stream = [IO.File]::Create($target)
    } elseif ($kind -ceq 'E') {
      $stream.Close()
      $stream = [IO.File]::OpenRead($target)
      $sum = [BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($stream)).Replace('-', '').ToLower()
      $stream.Close()
      $stream = $null
      if ($sum -cne $rest) { throw "what arrived in $target is not what was sent" }
      $count++
    } elseif ($kind -ceq '.') {
      $ended = $true
      break
    }
  }
  if (-not $ended) { throw 'the data did not arrive whole' }
  [Console]::Out.WriteLine("vgo-ok $count")
} catch {
  [Console]::Error.WriteLine(($_.Exception.Message -replace '\s+', ' '))
  exit 1
} finally {
  if ($null -ne $stream) { $stream.Close() }
}
exit 0`

// downloadScript writes the file named on standard input to standard output:
// lines "+<data>", then "E<sha256>".
const downloadScript = `$ErrorActionPreference = 'Stop'
$file = $null
try {
  $name = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadLine()))
  $source = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($name)
  if ([IO.Directory]::Exists($source)) { throw 'it is a directory' }
  $file = [IO.File]::OpenRead($source)
  $sha = [Security.Cryptography.SHA256]::Create()
  $buffer = [byte[]]@(0) * 24000
  while (($n = $file.Read($buffer, 0, $buffer.Length)) -gt 0) {
    [void]$sha.TransformBlock($buffer, 0, $n, $null, 0)
    [Console]::Out.WriteLine('+' + [Convert]::ToBase64String($buffer, 0, $n))
  }
  [void]$sha.TransformFinalBlock($buffer, 0, 0)
  [Console]::Out.WriteLine('E' + [BitConverter]::ToString($sha.Hash).Replace('-', '').ToLower())
} catch {
  [Console]::Error.WriteLine(($_.Exception.Message -replace '\s+', ' '))
  exit 1
} finally {
  if ($null -ne $file) { $file.Close() }
}
exit 0`

// stderrTail keeps the end of what a transfer wrote to standard error.
type stderrTail struct{ text []byte }

func (s *stderrTail) Write(p []byte) (int, error) {
	s.text = append(s.text, p...)
	if drop := len(s.text) - 4096; drop > 0 {
		s.text = append(s.text[:0], s.text[drop:]...)
	}
	return len(p), nil
}

func transferError(from, to, reason string) error {
	if strings.Contains(reason, "is denied") {
		return ErrPermissionDenied.With("from", from).With("to", to).With("reason", reason)
	}
	return ErrTransfer.With("from", from).With("to", to).With("reason", reason)
}

// item is a directory or a file to copy. path is empty for a directory.
type item struct {
	below string // where, below the destination; "" is the destination itself
	path  string
	name  string
}

// plan lists what an upload copies, with Vagrant's rules: a directory goes into
// "to" under its own name, unless "from" ends in "/.", which copies its
// contents. A file goes into "to" when that ends with a separator or is a
// directory of the machine.
func plan(from, to string) (string, []item, error) {
	info, err := os.Stat(from)
	if err != nil {
		return "", nil, transferError(from, to, err.Error())
	}
	if !info.IsDir() {
		name := filepath.Base(from)
		if strings.HasSuffix(to, "/") || strings.HasSuffix(to, `\`) {
			to += name
		}
		return to, []item{{path: from, name: name}}, nil
	}
	if from != "." && !strings.HasSuffix(filepath.ToSlash(from), "/.") {
		absolute, err := filepath.Abs(from)
		if err != nil {
			return "", nil, transferError(from, to, err.Error())
		}
		to = strings.TrimRight(to, `/\`) + "/" + filepath.Base(absolute)
	}
	var items []item
	// Links are followed, as Vagrant does, but not into a directory that is
	// being copied already.
	var walk func(from, below string, above []fs.FileInfo) error
	walk = func(from, below string, above []fs.FileInfo) error {
		self, err := os.Stat(from)
		if err != nil {
			return transferError(from, to, err.Error())
		}
		if slices.ContainsFunc(above, func(a fs.FileInfo) bool { return os.SameFile(a, self) }) {
			return transferError(from, to, "the directory contains a link to itself")
		}
		above = append(above, self)
		items = append(items, item{below: below})
		entries, err := os.ReadDir(from)
		if err != nil {
			return transferError(from, to, err.Error())
		}
		for _, entry := range entries {
			source, target := filepath.Join(from, entry.Name()), path.Join(below, entry.Name())
			info, err := os.Stat(source)
			if err != nil {
				return transferError(source, to, err.Error())
			}
			switch {
			case info.IsDir():
				err = walk(source, target, above)
			case info.Mode().IsRegular():
				items = append(items, item{below: target, path: source, name: entry.Name()})
			default:
				err = transferError(source, to, "it is not a file or a directory")
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(filepath.Clean(from), "", nil); err != nil {
		return "", nil, err
	}
	return to, items, nil
}

// writeItems writes the input of uploadScript.
func writeItems(w io.Writer, root string, items []item) error {
	line := func(kind, text string) error {
		if _, err := io.WriteString(w, kind+text+"\r\n"); err != nil {
			return fmt.Errorf("send the file: %w", err)
		}
		return nil
	}
	if err := line("R", base64Text(root)); err != nil {
		return err
	}
	for _, it := range items {
		if it.path == "" {
			if err := line("D", base64Text(it.below)); err != nil {
				return err
			}
			continue
		}
		if err := line("F", base64Text(it.below)+" "+base64Text(it.name)); err != nil {
			return err
		}
		if err := writeFile(line, it.path); err != nil {
			return err
		}
	}
	return line(endOfInput, "")
}

func writeFile(line func(kind, text string) error, name string) (err error) {
	f, err := os.Open(name)
	if err != nil {
		return fmt.Errorf("read the file to copy: %w", err)
	}
	defer func() {
		if closeErr := f.Close(); err == nil && closeErr != nil {
			err = fmt.Errorf("close the file that was copied: %w", closeErr)
		}
	}()
	sum := sha256.New()
	buffer := make([]byte, lineBytes)
	for {
		n, err := io.ReadFull(f, buffer)
		if n > 0 {
			_, _ = sum.Write(buffer[:n]) // hash writes never fail
			if sent := line("+", base64.StdEncoding.EncodeToString(buffer[:n])); sent != nil {
				return sent
			}
		}
		switch {
		case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
			return line("E", hex.EncodeToString(sum.Sum(nil)))
		case err != nil:
			return fmt.Errorf("read the file to copy: %w", err)
		}
	}
}

// Upload copies a file or a directory into the machine. Parent directories are
// made. "~" is the home directory of the user vgo logs in as, and a path that
// starts with "/" is on the current drive, as PowerShell reads it.
func (c *Communicator) Upload(ctx context.Context, from, to string) error {
	root, items, err := plan(from, to)
	if err != nil {
		return err
	}
	ctx, cancel := withInterrupt(ctx)
	defer cancel()

	input, output := io.Pipe()
	written := make(chan struct{})
	go func() {
		defer close(written)
		buffered := bufio.NewWriterSize(output, inputChunk)
		failed := writeItems(buffered, root, items)
		if failed == nil {
			failed = buffered.Flush()
		}
		_ = output.CloseWithError(failed) // never fails
	}()
	defer func() {
		_ = input.Close() // ends the writer when the command ended early
		<-written
	}()

	var out bytes.Buffer
	problem := &stderrTail{}
	status, err := c.run(ctx, execution{line: encoded(wrap(uploadScript)), stdin: input, stdout: &out, stderr: problem})
	switch {
	case errors.Is(err, io.ErrClosedPipe):
		return transferError(from, to, "the machine stopped reading")
	case err != nil:
		return err
	case status != 0:
		return transferError(from, to, strings.TrimSpace(string(problem.text)))
	}
	files := 0
	for _, it := range items {
		if it.path != "" {
			files++
		}
	}
	if !strings.Contains(out.String(), "vgo-ok "+strconv.Itoa(files)) {
		return transferError(from, to, "the machine did not say that all files arrived")
	}
	return nil
}

// received decodes the output of downloadScript.
type received struct {
	to       io.Writer
	sum      hash.Hash
	held     []byte
	complete bool
	err      error
}

func (r *received) Write(p []byte) (int, error) {
	r.held = append(r.held, p...)
	for {
		at := bytes.IndexByte(r.held, '\n')
		if at < 0 {
			return len(p), nil
		}
		r.line(strings.TrimRight(string(r.held[:at]), "\r"))
		r.held = r.held[at+1:]
	}
}

// line takes one line; what is not of the script, such as a greeting of a
// shell, is passed over.
func (r *received) line(line string) {
	if r.err != nil || line == "" {
		return
	}
	switch line[0] {
	case '+':
		data, err := base64.StdEncoding.DecodeString(line[1:])
		if err != nil {
			r.err = fmt.Errorf("what arrived is damaged: %w", err)
			return
		}
		_, _ = r.sum.Write(data) // hash writes never fail
		if _, err := r.to.Write(data); err != nil {
			r.err = err
		}
	case 'E':
		r.complete = line[1:] == hex.EncodeToString(r.sum.Sum(nil))
		if !r.complete {
			r.err = errors.New("what arrived is not what was sent")
		}
	}
}

// Download copies a file of the machine to this computer. If "to" is a
// directory the file goes into it. A failed download leaves "to" as it was.
// The new file is readable by its owner only, for it may hold a secret.
func (c *Communicator) Download(ctx context.Context, from, to string) (err error) {
	if info, statErr := os.Stat(to); statErr == nil && info.IsDir() {
		to = filepath.Join(to, path.Base(strings.ReplaceAll(from, `\`, "/")))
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

	ctx, cancel := withInterrupt(ctx)
	defer cancel()
	out := &received{to: tmp, sum: sha256.New()}
	problem := &stderrTail{}
	status, err := c.run(ctx, execution{
		line: encoded(wrap(downloadScript)), stdin: strings.NewReader(base64Text(from) + "\r\n"),
		stdout: out, stderr: problem,
	})
	switch {
	case err != nil:
		return err
	case status != 0:
		return transferError(from, to, strings.TrimSpace(string(problem.text)))
	case out.err != nil:
		return transferError(from, to, out.err.Error())
	case !out.complete:
		return transferError(from, to, "the machine did not send the whole file")
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return transferError(from, to, err.Error())
	}
	return keys.Rename(tmp.Name(), to) //nolint:wrapcheck // already names the files
}

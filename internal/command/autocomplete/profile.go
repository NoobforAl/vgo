// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package autocomplete

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/NoobforAl/vgo/internal/state"
)

// The block vgo adds to a shell profile starts and ends with these lines. They
// differ from Vagrant's ("# >>>> Vagrant command completion"), so neither
// program takes the other's block.
const (
	startMarker = "# >>>> vgo command completion (start)"
	endMarker   = "# <<<< vgo command completion (end)"
)

// block is what install appends to a profile. Its first newline keeps it off the
// last line of the profile; uninstall removes that newline again.
func block(body string) string {
	return "\n" + startMarker + "\n" + body + "\n" + endMarker + "\n"
}

// findBlock returns where the block of vgo is in content, its first newline
// included. A start without an end, or two blocks, are errors: the profile was
// changed by hand and vgo must not guess.
func findBlock(content string) (start, end int, found bool, err error) {
	at := strings.Index(content, startMarker)
	if at < 0 {
		if strings.Contains(content, endMarker) {
			return 0, 0, false, errors.New("it has the end line of the vgo block but not its start line")
		}
		return 0, 0, false, nil
	}
	length := strings.Index(content[at:], endMarker)
	if length < 0 {
		return 0, 0, false, errors.New("it has the start line of the vgo block but not its end line")
	}
	end = at + length + len(endMarker)
	crlf := strings.HasPrefix(content[end:], "\r\n")
	switch {
	case crlf:
		end += 2
	case strings.HasPrefix(content[end:], "\n"):
		end++
	}
	if strings.Contains(content[end:], startMarker) {
		return 0, 0, false, errors.New("it has more than one vgo block")
	}
	start = at
	if start > 0 && content[start-1] == '\n' {
		start--
		// An editor may have changed every line ending to CRLF.
		if crlf && start > 0 && content[start-1] == '\r' {
			start--
		}
	}
	return start, end, true, nil
}

// withBlock returns content with the block of body in it, and whether that
// changed anything. An older block is replaced where it is.
func withBlock(content, body string) (string, bool, error) {
	start, end, found, err := findBlock(content)
	if err != nil {
		return "", false, err
	}
	want := block(body)
	if !found {
		return content + want, true, nil
	}
	if content[start:end] == want {
		return content, false, nil
	}
	return content[:start] + want + content[end:], true, nil
}

// withoutBlock returns content without the block, and whether there was one.
func withoutBlock(content string) (string, bool, error) {
	start, end, found, err := findBlock(content)
	if err != nil || !found {
		return content, false, err
	}
	return content[:start] + content[end:], true, nil
}

// readProfile reads a profile. A missing one reads as empty with exists false.
func readProfile(path string) (content string, exists bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read the shell profile: %w", err)
	}
	return string(data), true, nil
}

// writeProfile replaces a profile in one step. A link is followed, so a profile
// kept elsewhere (by a dotfiles tool, say) stays a link. A new profile, and the
// directory it needs, are created.
func writeProfile(path, content string) error {
	target := path
	mode := fs.FileMode(0o644)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
		if info, err := os.Stat(target); err == nil {
			mode = info.Mode().Perm()
		}
	} else if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("create the directory of the shell profile: %w", err)
	}
	if err := state.WriteFileAtomic(target, []byte(content), mode); err != nil {
		return fmt.Errorf("write the shell profile: %w", err)
	}
	return nil
}

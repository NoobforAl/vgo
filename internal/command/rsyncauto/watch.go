// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package rsyncauto

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// matcher says whether a path, relative to its root and with "/", is left out.
type matcher func(rel string, dir bool) bool

// excludeMatcher understands an rsync exclude pattern. It returns nil for one
// it cannot follow: watching too much only costs a sync that copies nothing.
func excludeMatcher(pattern string) matcher {
	if strings.HasPrefix(pattern, "+ ") {
		return nil
	}
	pattern = strings.TrimPrefix(pattern, "- ")
	dirOnly := false
	if rest, ok := strings.CutSuffix(pattern, "/***"); ok {
		pattern, dirOnly = rest, true
	}
	if rest, ok := strings.CutSuffix(pattern, "/"); ok {
		pattern, dirOnly = rest, true
	}
	pattern, anchored := strings.CutPrefix(pattern, "/")
	if pattern == "" {
		return nil
	}

	var b strings.Builder
	if anchored {
		b.WriteString("^")
	} else {
		b.WriteString("(^|/)")
	}
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				b.WriteString(".*")
				i++
				continue
			}
			b.WriteString("[^/]*")
		case '?':
			b.WriteString("[^/]")
		case '[':
			end := strings.IndexByte(pattern[i+1:], ']')
			if end < 1 {
				return nil
			}
			class := pattern[i+1 : i+1+end]
			if rest, ok := strings.CutPrefix(class, "!"); ok {
				class = "^" + rest
			}
			b.WriteString("[" + class + "]")
			i += end + 1
		case '\\':
			return nil
		default:
			b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil
	}
	return func(rel string, dir bool) bool { return (!dirOnly || dir) && re.MatchString(rel) }
}

// ignored returns what is not watched in one folder: the state directories and
// what its settings exclude. With rules of the user that may bring a path back,
// only the state directories are left out.
func ignored(state []string, exclude, args []string) matcher {
	patterns := slices.Clone(state)
	if !slices.ContainsFunc(args, func(a string) bool {
		return a == "-f" || strings.HasPrefix(a, "--include") || strings.HasPrefix(a, "--filter")
	}) {
		patterns = append(patterns, exclude...)
	}
	var matchers []matcher
	for _, p := range patterns {
		if m := excludeMatcher(p); m != nil {
			matchers = append(matchers, m)
		}
	}
	return func(rel string, dir bool) bool {
		return slices.ContainsFunc(matchers, func(m matcher) bool { return m(rel, dir) })
	}
}

// entry is what tells whether a file changed.
type entry struct {
	size     int64
	modified int64
	mode     fs.FileMode
}

// snapshot describes every file below root that skip keeps. It follows links,
// as rsync does with --copy-links, but not into a directory it is in already.
// What cannot be read is left out.
func snapshot(root string, skip matcher) map[string]entry {
	out := map[string]entry{}
	var walk func(dir, rel string, above []fs.FileInfo)
	walk = func(dir, rel string, above []fs.FileInfo) {
		self, err := os.Stat(dir)
		if err != nil || slices.ContainsFunc(above, func(a fs.FileInfo) bool { return os.SameFile(a, self) }) {
			return
		}
		above = append(above, self)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			path, name := filepath.Join(dir, e.Name()), rel+e.Name()
			info, err := os.Stat(path)
			if err != nil {
				// A link that leads nowhere is still copied as a link.
				if info, err = os.Lstat(path); err != nil {
					continue
				}
			}
			if skip(name, info.IsDir()) {
				continue
			}
			if info.IsDir() {
				// Its time changes with what is left out, too.
				out[name] = entry{mode: info.Mode()}
				walk(path, name+"/", above)
				continue
			}
			out[name] = entry{size: info.Size(), modified: info.ModTime().UnixNano(), mode: info.Mode()}
		}
	}
	walk(root, "", nil)
	return out
}

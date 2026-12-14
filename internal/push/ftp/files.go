// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package ftp

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/push"
)

// neverUploaded are version control and state directories. The state directories
// hold the private keys of machines. Vagrant leaves out only those at the top of
// the directory; vgo leaves them out at any depth.
var neverUploaded = []string{".git", ".hg", ".svn", ".vagrant", ".vgo"}

// maxLinks bounds the links followed to find where a path leads.
const maxLinks = 40

// file is one file to upload.
type file struct {
	local  string // its path, as shown to the user
	remote string // its place under the destination, "/" separated
	root   string // the directory it is opened in, links resolved
	name   string // its path in root, with no link on the way
}

// open opens the file without leaving its root, even if a link has been put in
// the way since it was chosen.
func (f file) open() (*os.File, error) {
	opened, err := os.OpenInRoot(f.root, f.name)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", f.local, err)
	}
	return opened, nil
}

// area is a tree files are chosen from.
type area struct {
	logical  string // as the configuration names it
	real     string // where that leads
	boundary string // what a link in it may not leave
}

type selector struct {
	project, realProject string
	base                 string // dir of the push
	windows              bool
	exclude              []*regexp.Regexp
	files                map[string]file // by remote name
	skipped              []string
}

// selectFiles chooses what a push uploads, sorted by remote name, and says what
// it left out for a reason the user may not expect.
func selectFiles(env push.Env, cfg config.FTPPush) ([]file, []string, error) {
	realProject, err := resolve(env.Root)
	if err != nil {
		return nil, nil, fmt.Errorf("look at the project directory: %w", err)
	}
	s := &selector{
		project: filepath.Clean(env.Root), realProject: realProject,
		base: env.Path(cfg.Dir.V), windows: env.Platform.OS == "windows",
		files: map[string]file{},
	}
	if err = s.compileExcludes(cfg.Exclude.V); err != nil {
		return nil, nil, err
	}

	base, err := s.open(s.base)
	if err != nil {
		return nil, nil, ErrDirectory.With("path", s.base).Wrap(err)
	}
	if info, statErr := os.Stat(base.real); statErr != nil || !info.IsDir() {
		return nil, nil, ErrDirectory.With("path", s.base)
	}
	if err = s.walk(base); err != nil {
		return nil, nil, err
	}
	for _, include := range cfg.Include.V {
		if err = s.include(env, include); err != nil {
			return nil, nil, err
		}
	}

	out := make([]file, 0, len(s.files))
	for _, f := range s.files {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b file) int { return strings.Compare(a.remote, b.remote) })
	slices.Sort(s.skipped)
	return out, slices.Compact(s.skipped), nil
}

// open finds where logical leads. A path written inside the project may not lead
// out of it through a link; one the user wrote outside it is taken as meant.
func (s *selector) open(logical string) (area, error) {
	target, err := resolve(logical)
	if err != nil {
		return area{}, err
	}
	boundary := target
	if within(s.project, logical) {
		boundary = s.realProject
		if !within(boundary, target) {
			return area{}, ErrOutside.With("path", logical).With("target", target)
		}
	} else if info, err := os.Stat(target); err == nil && !info.IsDir() {
		boundary = filepath.Dir(target)
	}
	return area{logical: logical, real: target, boundary: boundary}, nil
}

// walk takes the files of an area. It goes into no directory that is a link.
func (s *selector) walk(a area) error {
	err := filepath.WalkDir(a.real, func(actual string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(a.real, actual)
		if err != nil {
			return fmt.Errorf("place %s: %w", actual, err)
		}
		if rel != "." && hidden(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			return s.consider(a.boundary, filepath.Join(a.logical, rel), actual, d.Type(), a.logical)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("read %s: %w", a.logical, err)
	}
	return nil
}

// consider adds the file or link at actual, which the configuration reaches as
// logical, unless something rules it out. top is the tree it was found in.
func (s *selector) consider(boundary, logical, actual string, mode fs.FileMode, top string) error {
	remote := s.remoteName(logical, top)
	if s.excluded(logical, remote) {
		return nil
	}
	skip := func(why string) error {
		s.skipped = append(s.skipped, "not uploading "+logical+": "+why)
		return nil
	}
	switch {
	case mode.IsRegular():
	// A junction of Windows is "irregular".
	case mode&(fs.ModeSymlink|fs.ModeIrregular) != 0:
		target, err := resolve(actual)
		if err != nil {
			return skip("it is a link and where it leads cannot be found")
		}
		if !within(boundary, target) {
			return skip("it is a link that leads out of the project, to " + target)
		}
		info, err := os.Lstat(target)
		switch {
		case err != nil:
			return skip("it is a link and where it leads cannot be read")
		case info.IsDir():
			return skip("it is a link to a directory, which is not followed")
		case !info.Mode().IsRegular():
			return skip("it is a link to something that is not a file")
		}
		actual = target
	default:
		return skip("it is not a regular file")
	}

	name, err := filepath.Rel(boundary, actual)
	if err != nil {
		return fmt.Errorf("place %s: %w", logical, err)
	}
	// A link must not be a way into what is never uploaded.
	if slices.ContainsFunc(strings.Split(filepath.ToSlash(name), "/"), hidden) {
		return skip("it leads into a version control or state directory")
	}
	found := file{local: logical, remote: remote, root: boundary, name: name}
	if other, ok := s.files[remote]; ok {
		if other.local != logical {
			return ErrSameName.With("first", other.local).With("second", logical).With("remote", remote)
		}
		return nil
	}
	s.files[remote] = found
	return nil
}

// remoteName places a file under the destination: as under dir, else as under
// the project, else under the name of what was included.
func (s *selector) remoteName(logical, top string) string {
	for _, from := range []string{s.base, s.project, filepath.Dir(top)} {
		if within(from, logical) {
			if rel, err := filepath.Rel(from, logical); err == nil && rel != "." {
				return filepath.ToSlash(rel)
			}
		}
	}
	return filepath.Base(logical)
}

// hidden reports whether a name is one that is never uploaded. Case is ignored
// everywhere, to err on the side of not sending.
func hidden(name string) bool {
	return slices.ContainsFunc(neverUploaded, func(x string) bool { return strings.EqualFold(x, name) })
}

// excluded applies the patterns as Vagrant means them: against the path under
// dir, or against the whole path for a file outside dir.
func (s *selector) excluded(logical, remote string) bool {
	if slices.ContainsFunc(strings.Split(remote, "/"), hidden) {
		return true
	}
	name := filepath.ToSlash(logical)
	if within(s.base, logical) {
		name = remote
	}
	return slices.ContainsFunc(s.exclude, func(r *regexp.Regexp) bool { return r.MatchString(name) })
}

// compileExcludes prepares the patterns. As with Ruby's File.fnmatch, "*" also
// matches "/", and a pattern that names a directory leaves out all in it.
func (s *selector) compileExcludes(patterns []string) error {
	for _, written := range patterns {
		p := written
		if s.windows {
			p = strings.ReplaceAll(p, `\`, "/")
		}
		p = strings.TrimSuffix(strings.TrimPrefix(p, "./"), "/")
		for _, each := range []string{p, p + "/*"} {
			r, err := compile(each, false, s.windows)
			if err != nil {
				return ErrPattern.With("pattern", written).Wrap(err)
			}
			s.exclude = append(s.exclude, r)
		}
	}
	return nil
}

// include adds what one include names: a file, a directory with all in it, or a
// pattern as Ruby's Dir.glob reads it.
func (s *selector) include(env push.Env, include string) error {
	written := include
	if s.windows {
		written = strings.ReplaceAll(written, `\`, "/")
	}
	anchor, rest := s.base, strings.Split(path.Clean(written), "/")
	if filepath.IsAbs(include) || strings.HasPrefix(written, "/") || strings.HasPrefix(written, "~") {
		full := env.Path(include)
		volume := filepath.VolumeName(full)
		anchor = volume + string(filepath.Separator)
		rest = strings.Split(strings.Trim(filepath.ToSlash(full[len(volume):]), "/"), "/")
	}
	// The leading parts with no pattern in them are taken as they are, as is a
	// path that exists under this very name: a directory may have "[" in it.
	if full := filepath.Join(append([]string{anchor}, rest...)...); exists(full) {
		anchor, rest = full, nil
	}
	for len(rest) > 0 && !strings.ContainsAny(rest[0], "*?[{") {
		anchor = filepath.Join(anchor, rest[0])
		rest = rest[1:]
	}

	top, err := s.open(anchor)
	if errors.Is(err, fs.ErrNotExist) {
		s.skipped = append(s.skipped, "include "+include+" matches nothing")
		return nil
	}
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return s.walk(top)
	}

	pattern, err := compile(strings.Join(rest, "/"), true, s.windows)
	if err != nil {
		return ErrPattern.With("pattern", include).Wrap(err)
	}
	matched := false
	err = filepath.WalkDir(top.real, func(actual string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(top.real, actual)
		if err != nil {
			return fmt.Errorf("place %s: %w", actual, err)
		}
		if rel != "." && hidden(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if rel == "." || !pattern.MatchString(filepath.ToSlash(rel)) {
			return nil
		}
		matched = true
		logical := filepath.Join(top.logical, rel)
		if !d.IsDir() {
			return s.consider(top.boundary, logical, actual, d.Type(), logical)
		}
		if err = s.walk(area{logical: logical, real: actual, boundary: top.boundary}); err != nil {
			return err
		}
		return fs.SkipDir
	})
	if err != nil {
		return fmt.Errorf("include %s: %w", include, err)
	}
	if !matched {
		s.skipped = append(s.skipped, "include "+include+" matches nothing")
	}
	return nil
}

func exists(name string) bool {
	_, err := os.Lstat(name)
	return err == nil
}

// compile turns a shell pattern into an expression. With pathname, as in
// Dir.glob, "*" and "?" stop at "/", "**/" crosses directories and "{a,b}" is a
// choice.
func compile(pattern string, pathname, ignoreCase bool) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("(?s")
	if ignoreCase {
		b.WriteString("i")
	}
	b.WriteString(")^")
	in := []rune(pattern)
	braces := 0
	for i := 0; i < len(in); i++ {
		switch r := in[i]; {
		case r == '*' && !pathname:
			b.WriteString(".*")
		case r == '*' && i+2 < len(in) && in[i+1] == '*' && in[i+2] == '/':
			b.WriteString("(?:.*/)?")
			i += 2
		case r == '*':
			b.WriteString("[^/]*")
		case r == '?' && pathname:
			b.WriteString("[^/]")
		case r == '?':
			b.WriteString(".")
		case r == '[':
			end := slices.Index(in[min(i+2, len(in)):], ']')
			if end < 0 {
				b.WriteString(`\[`)
				continue
			}
			end += i + 2
			class := in[i+1 : end]
			b.WriteByte('[')
			if class[0] == '!' || class[0] == '^' {
				b.WriteByte('^')
				class = class[1:]
			}
			for _, c := range class {
				if c == '\\' || c == '[' || c == '^' {
					b.WriteByte('\\')
				}
				b.WriteRune(c)
			}
			b.WriteByte(']')
			i = end
		case r == '\\' && i+1 < len(in):
			i++
			b.WriteString(regexp.QuoteMeta(string(in[i])))
		case r == '{' && pathname:
			braces++
			b.WriteString("(?:")
		case r == '}' && braces > 0:
			braces--
			b.WriteString(")")
		case r == ',' && braces > 0:
			b.WriteString("|")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	compiled, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("read the pattern: %w", err)
	}
	return compiled, nil
}

// within reports whether name is dir or lies under it.
func within(dir, name string) bool {
	rel, err := filepath.Rel(dir, name)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolve follows every link on the way to name, symbolic links and the
// junctions of Windows alike, which filepath.EvalSymlinks does not.
func resolve(name string) (string, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", name, err)
	}
	split := func(p string) []string {
		return strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == filepath.Separator })
	}
	separator := string(filepath.Separator)
	volume := filepath.VolumeName(abs)
	done, rest := volume+separator, split(abs[len(volume):])
	for links := 0; len(rest) > 0; {
		part := rest[0]
		rest = rest[1:]
		if part == "." {
			continue
		}
		if part == ".." {
			done = filepath.Dir(done)
			continue
		}
		next := filepath.Join(done, part)
		info, err := os.Lstat(next)
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w", name, err)
		}
		if info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
			done = next
			continue
		}
		if links++; links > maxLinks {
			return "", fmt.Errorf("resolve %s: too many links", name)
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w", name, err)
		}
		volume = filepath.VolumeName(target)
		switch {
		case filepath.IsAbs(target):
			done, target = volume+separator, target[len(volume):]
		case target != "" && os.IsPathSeparator(target[0]):
			done = filepath.VolumeName(done) + separator
		}
		rest = append(split(target), rest...)
	}
	return done, nil
}

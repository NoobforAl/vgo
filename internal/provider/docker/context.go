// SPDX-License-Identifier: MIT

package docker

import (
	"archive/tar"
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// ignoreRule is one line of .dockerignore.
type ignoreRule struct {
	segments []string
	keep     bool // the line started with "!"
}

// ignoreRules reads .dockerignore of dir, if it has one.
func ignoreRules(dir string) ([]ignoreRule, error) {
	f, err := os.Open(filepath.Join(dir, ".dockerignore"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read .dockerignore: %w", err)
	}
	defer func() { _ = f.Close() }()

	var out []ignoreRule
	lines := bufio.NewScanner(f)
	for first := true; lines.Scan(); first = false {
		line := lines.Text()
		if first {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		// The docker program reads comments before it trims a line.
		if strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(line)
		rule := ignoreRule{}
		if rest, ok := strings.CutPrefix(line, "!"); ok {
			rule.keep, line = true, strings.TrimSpace(rest)
		}
		if line == "" {
			continue
		}
		line = strings.TrimPrefix(path.Clean(filepath.ToSlash(line)), "/")
		rule.segments = strings.Split(line, "/")
		for _, s := range rule.segments {
			if _, err := path.Match(s, ""); err != nil {
				return nil, fmt.Errorf(".dockerignore: %q is not a pattern: %w", line, err)
			}
		}
		out = append(out, rule)
	}
	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("read .dockerignore: %w", err)
	}
	return out, nil
}

// matchSegments matches a path against a pattern, where "**" stands for any
// number of directories.
func matchSegments(pattern, name []string) bool {
	if len(pattern) == 0 {
		return len(name) == 0
	}
	if pattern[0] == "**" {
		// A "**" at the end takes everything below, not the directory itself.
		if len(pattern) == 1 {
			return len(name) > 0
		}
		for i := range len(name) + 1 {
			if matchSegments(pattern[1:], name[i:]) {
				return true
			}
		}
		return false
	}
	if len(name) == 0 {
		return false
	}
	ok, err := path.Match(pattern[0], name[0])
	return err == nil && ok && matchSegments(pattern[1:], name[1:])
}

// ignored reports whether the rules leave a file out. The last rule that
// matches it, or a directory above it, decides.
func ignored(rules []ignoreRule, name string) bool {
	segments := strings.Split(name, "/")
	out := false
	for _, r := range rules {
		for i := 1; i <= len(segments); i++ {
			if matchSegments(r.segments, segments[:i]) {
				out = !r.keep
				break
			}
		}
	}
	return out
}

// buildContext packs dir as the engine wants it, without what .dockerignore
// leaves out and without the directories in never. The file is read while the
// caller reads the result, which the caller closes.
func buildContext(dir, dockerfile string, never []string) (io.ReadCloser, error) {
	rules, err := ignoreRules(dir)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(dockerfile))); err != nil {
		return nil, fmt.Errorf("the Dockerfile cannot be read: %w", err)
	}
	read, write := io.Pipe()
	go func() {
		archive := tar.NewWriter(write)
		err := pack(archive, dir, dockerfile, never, rules)
		if err == nil {
			err = archive.Close()
		}
		// Closing with nil is the end of the stream.
		write.CloseWithError(err)
	}()
	return read, nil
}

func pack(archive *tar.Writer, dir, dockerfile string, never []string, rules []ignoreRule) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open the build directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	negated := slices.ContainsFunc(rules, func(r ignoreRule) bool { return r.keep })

	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("read the build directory: %w", err)
		}
		if name == "." {
			return nil
		}
		if slices.Contains(never, name) {
			return fs.SkipDir
		}
		// The engine needs these two whatever the rules say.
		if name != dockerfile && name != ".dockerignore" && ignored(rules, name) {
			// A later "!" may keep a file inside, so the directory is read.
			if entry.IsDir() && !negated && !strings.HasPrefix(dockerfile, name+"/") {
				return fs.SkipDir
			}
			return nil
		}
		return packEntry(archive, root, name, entry)
	})
	if err != nil {
		return fmt.Errorf("pack the build directory: %w", err)
	}
	return nil
}

func packEntry(archive *tar.Writer, root *os.Root, name string, entry fs.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return fmt.Errorf("read the build directory: %w", err)
	}
	var link string
	switch mode := info.Mode(); {
	case mode&fs.ModeSymlink != 0:
		if link, err = root.Readlink(name); err != nil {
			return fmt.Errorf("read the link %s: %w", name, err)
		}
	case !mode.IsDir() && !mode.IsRegular():
		return nil // sockets, pipes and devices are not part of an image
	}
	header, err := tar.FileInfoHeader(info, filepath.ToSlash(link))
	if err != nil {
		return fmt.Errorf("pack %s: %w", name, err)
	}
	header.Name = name
	if info.IsDir() {
		header.Name += "/"
	}
	// The owner on this computer says nothing about the one in the image.
	header.Uid, header.Gid, header.Uname, header.Gname = 0, 0, "", ""
	if runtime.GOOS == "windows" {
		// Windows has no mode bits; the docker program does the same.
		header.Mode = 0o755
	}
	if err = archive.WriteHeader(header); err != nil {
		return fmt.Errorf("pack %s: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	f, err := root.Open(name)
	if err != nil {
		return fmt.Errorf("pack %s: %w", name, err)
	}
	defer func() { _ = f.Close() }()
	if _, err := io.CopyN(archive, f, header.Size); err != nil {
		return fmt.Errorf("pack %s: %w", name, err)
	}
	return nil
}

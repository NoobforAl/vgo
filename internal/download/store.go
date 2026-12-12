// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package download

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"

	"github.com/NoobforAl/vgo/internal/state"
)

const (
	filePrefix  = "dl-"
	metaVersion = 1
	// maxAge is how long an untouched file is kept.
	maxAge   = 7 * 24 * time.Hour
	lockPoll = 50 * time.Millisecond
	// removeWait is how long Remove waits for another user of the file.
	removeWait = 2 * time.Second
)

// ownFile matches the files of a download, and the temporary files left when
// writing its metadata is cut short. Other files in the directory are not ours.
var ownFile = regexp.MustCompile(`^\.?dl-([0-9a-f]{16})(\.part|\.json|\.json\.tmp-\d+)?$`)

// finishedFile matches the name of a finished download.
var finishedFile = regexp.MustCompile(`^dl-([0-9a-f]{16})$`)

// files are the paths of one download.
type files struct {
	final, part, meta, lock string
}

func (m *Manager) files(id string) files {
	base := filepath.Join(m.dir, filePrefix+id)
	return files{final: base, part: base + ".part", meta: base + ".json", lock: base + ".lock"}
}

// metadata is what is remembered about a download. It holds no secrets.
type metadata struct {
	Version         int    `json:"version"`
	URL             string `json:"url"` // secrets masked
	Label           string `json:"label,omitempty"`
	ETag            string `json:"etag,omitempty"`
	LastModified    string `json:"last_modified,omitempty"`
	Size            int64  `json:"size,omitempty"` // 0 is unknown
	ChecksumType    string `json:"checksum_type,omitempty"`
	Checksum        string `json:"checksum,omitempty"`
	TLS             TLS    `json:"tls"`
	LocationTrusted bool   `json:"location_trusted,omitempty"`
	NotResumable    string `json:"not_resumable,omitempty"`
	Complete        bool   `json:"complete,omitempty"`
}

// strongETag is the entity tag, if it promises identical bytes.
func (md metadata) strongETag() string {
	if strings.HasPrefix(md.ETag, "W/") {
		return ""
	}
	return md.ETag
}

// validator is the value for If-Range, or "".
func (md metadata) validator() string {
	if tag := md.strongETag(); tag != "" {
		return tag
	}
	return md.LastModified
}

// changed reports whether an answer is clearly about another file.
func (md metadata) changed(h http.Header) bool {
	etag, modified := h.Get("ETag"), h.Get("Last-Modified")
	return (etag != "" && md.ETag != "" && etag != md.ETag) ||
		(modified != "" && md.LastModified != "" && modified != md.LastModified)
}

// same reports whether an answer is clearly about the same file.
func (md metadata) same(h http.Header) bool {
	if tag := md.strongETag(); tag != "" {
		return h.Get("ETag") == tag
	}
	return md.LastModified != "" && h.Get("Last-Modified") == md.LastModified
}

// readMeta returns the metadata, or false if it is missing or unreadable.
func (f files) readMeta() (metadata, bool) {
	data, err := os.ReadFile(f.meta)
	if err != nil {
		return metadata{}, false
	}
	var md metadata
	if json.Unmarshal(data, &md) != nil || md.Version != metaVersion {
		return metadata{}, false
	}
	return md, true
}

func (f files) writeMeta(md metadata) error {
	data, err := json.Marshal(md)
	if err != nil {
		return fmt.Errorf("encode the download details: %w", err)
	}
	return state.WriteFileAtomic(f.meta, data, 0o600) //nolint:wrapcheck // names the file
}

// finalSize is the size of the finished file, or -1.
func (f files) finalSize() int64 {
	info, err := os.Stat(f.final)
	if err != nil {
		return -1
	}
	return info.Size()
}

// removePartial deletes the partial file before its metadata, so that neither is
// ever left beside data it does not describe.
func (f files) removePartial() error {
	if err := remove(f.part); err != nil {
		return err
	}
	return remove(f.meta)
}

func (f files) removeAll() error {
	return errors.Join(f.removePartial(), remove(f.final))
}

// Another process or a virus scanner holding a file makes Windows fail a rename
// or a delete for a moment.
func patiently(op func() error) error {
	var err error
	for wait := time.Millisecond; wait < time.Second; wait *= 2 {
		if err = op(); err == nil || errors.Is(err, fs.ErrNotExist) {
			return err
		}
		time.Sleep(wait)
	}
	return err
}

func remove(path string) error {
	err := patiently(func() error { return os.Remove(path) })
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete: %w", err)
	}
	return nil
}

func rename(from, to string) error {
	if err := patiently(func() error { return os.Rename(from, to) }); err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	return nil
}

// lock waits until this task is the only writer of the download. Closing the
// result releases it. The lock file stays on disk: deleting it would let two
// writers lock different files.
func (m *Manager) lock(ctx context.Context, t *target, f files) (*flock.Flock, error) {
	lock := flock.New(f.lock)
	ok, err := lock.TryLock()
	if err != nil {
		return nil, m.storage(err)
	}
	if ok {
		return lock, nil
	}
	m.say(t, "Waiting for another download of the same file to finish.")
	if _, err := lock.TryLockContext(ctx, lockPoll); err != nil {
		if ctx.Err() != nil {
			return nil, ErrInterrupted.Wrap(ctx.Err())
		}
		return nil, m.storage(err)
	}
	return lock, nil
}

// Remove deletes a finished file and its metadata. A file that another task is
// downloading or reusing is left alone and reported as ErrInUse.
func (m *Manager) Remove(r Result) error {
	match := finishedFile.FindStringSubmatch(filepath.Base(r.Path))
	if match == nil || filepath.Clean(filepath.Dir(r.Path)) != filepath.Clean(m.dir) {
		return ErrBadRequest.With("url", r.Path).With("reason", "it is not a file of this download directory")
	}
	id := match[1]
	f := m.files(id)
	lock := flock.New(f.lock)
	for deadline := time.Now().Add(removeWait); ; time.Sleep(lockPoll) {
		ok, err := lock.TryLock()
		if err != nil {
			return m.storage(err)
		}
		if ok {
			break
		}
		if time.Now().After(deadline) {
			return ErrInUse.With("id", id)
		}
	}
	defer func() { _ = lock.Close() }()
	if err := remove(f.final); err != nil {
		return m.storage(err)
	}
	// Metadata beside a partial file belongs to that newer download.
	if _, err := os.Stat(f.part); !errors.Is(err, fs.ErrNotExist) {
		return m.storage(err)
	}
	return m.storage(remove(f.meta))
}

// Partial is an unfinished download.
type Partial struct {
	ID      string
	URL     string // secrets masked; "" if unknown
	Done    int64
	Size    int64 // 0 is unknown
	Updated time.Time
	Active  bool // being downloaded now
	// NotResumable says why Resume cannot continue it, or is "".
	NotResumable string
}

// found is what the directory holds of one download.
type found struct {
	updated time.Time // the last write
	paths   []string
}

// scan lists the downloads in the directory by id.
func (m *Manager) scan() (map[string]found, error) {
	entries, err := os.ReadDir(m.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, m.storage(err)
	}
	all := map[string]found{}
	for _, entry := range entries {
		match := ownFile.FindStringSubmatch(entry.Name())
		if match == nil || entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue // finished or removed while we looked
		}
		if err != nil {
			return nil, m.storage(err)
		}
		one := all[match[1]]
		one.paths = append(one.paths, filepath.Join(m.dir, entry.Name()))
		if info.ModTime().After(one.updated) {
			one.updated = info.ModTime()
		}
		all[match[1]] = one
	}
	return all, nil
}

// List returns the unfinished downloads, the most recently written first. It
// writes nothing.
func (m *Manager) List() ([]Partial, error) {
	all, err := m.scan()
	if err != nil {
		return nil, err
	}
	var partials []Partial
	for id := range all {
		f := m.files(id)
		info, err := os.Stat(f.part)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, m.storage(err)
		}
		p := Partial{ID: id, Done: info.Size(), Updated: info.ModTime()}
		if md, ok := f.readMeta(); ok {
			p.URL, p.Size, p.NotResumable = md.URL, md.Size, md.NotResumable
		} else {
			p.NotResumable = "its details are missing"
		}
		if p.Active, err = held(f.lock); err != nil {
			return nil, m.storage(err)
		}
		partials = append(partials, p)
	}
	slices.SortFunc(partials, func(a, b Partial) int {
		if c := b.Updated.Compare(a.Updated); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return partials, nil
}

// held reports whether someone holds the lock file, without creating it.
func held(path string) (bool, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	lock := flock.New(path)
	ok, err := lock.TryLock()
	if err != nil {
		return false, fmt.Errorf("lock %q: %w", path, err)
	}
	if !ok {
		return true, nil
	}
	if err := lock.Close(); err != nil {
		return false, fmt.Errorf("unlock %q: %w", path, err)
	}
	return false, nil
}

// Resume continues the unfinished download whose id starts with id, or the most
// recent one if id is "".
func (m *Manager) Resume(ctx context.Context, id string) (Result, error) {
	partials, err := m.List()
	if err != nil {
		return Result{}, err
	}
	var matches []Partial
	for _, p := range partials {
		if strings.HasPrefix(p.ID, id) {
			matches = append(matches, p)
		}
	}
	switch {
	case len(matches) == 0:
		return Result{}, notFound(id)
	case len(matches) > 1 && id != "":
		return Result{}, ErrBadRequest.With("url", "download "+id).
			With("reason", "more than one download starts with that id")
	}
	p := matches[0]
	if p.NotResumable != "" {
		return Result{}, ErrNotResumable.With("id", p.ID).With("reason", p.NotResumable)
	}
	md, ok := m.files(p.ID).readMeta()
	if !ok {
		return Result{}, notFound(p.ID)
	}
	if md.TLS.Insecure {
		m.say(nil, "Certificate checks are off, as when this download was started.")
	}
	return m.Fetch(ctx, Request{
		URL:             md.URL,
		Checksum:        Checksum{Type: md.ChecksumType, Value: md.Checksum},
		TLS:             md.TLS,
		LocationTrusted: md.LocationTrusted,
		Label:           md.Label,
	})
}

// notFound reports that no download starts with id, which may be "".
func notFound(id string) error {
	which := ""
	if id != "" {
		which = " with the id " + id
	}
	return ErrNotFound.With("which", which)
}

// Cleaned says what Clean did.
type Cleaned struct {
	Removed int   // downloads deleted
	Bytes   int64 // disk space freed
	Busy    int   // downloads left because they are in use
}

// Clean deletes the partial and finished files of downloads that have not been
// written for olderThan; zero deletes all. Files in use are left.
func (m *Manager) Clean(olderThan time.Duration) (Cleaned, error) {
	return m.clean(olderThan, "")
}

// sweep drops forgotten files. It is housekeeping: a failure must not stop the
// download that triggered it.
func (m *Manager) sweep(except string) {
	if _, err := m.clean(maxAge, except); err != nil {
		m.say(nil, "Old downloads could not be deleted: "+err.Error())
	}
}

func (m *Manager) clean(olderThan time.Duration, except string) (Cleaned, error) {
	var done Cleaned
	all, err := m.scan()
	if err != nil {
		return done, err
	}
	var failures []error
	for id, one := range all {
		if id == except || (olderThan > 0 && m.now().Sub(one.updated) < olderThan) {
			continue
		}
		f := m.files(id)
		lock := flock.New(f.lock)
		ok, err := lock.TryLock()
		if err != nil {
			failures = append(failures, fmt.Errorf("lock %q: %w", f.lock, err))
			continue
		}
		if !ok {
			done.Busy++
			continue
		}
		var size int64
		for _, path := range one.paths {
			info, err := os.Stat(path)
			if err != nil {
				continue
			}
			if err := remove(path); err != nil {
				failures = append(failures, err)
				continue
			}
			size += info.Size()
		}
		done.Removed++
		done.Bytes += size
		failures = append(failures, lock.Close())
	}
	return done, m.storage(errors.Join(failures...))
}

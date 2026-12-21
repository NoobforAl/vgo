// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/ui"
)

const (
	defaultStall = time.Minute
	copyBuffer   = 64 << 10
)

// Options configures a Manager. Only Dir is required.
type Options struct {
	// Dir holds partial and finished files. It is created when first needed.
	Dir      string
	Progress ui.Progress // nil shows nothing
	// Notify receives messages the user should see, such as a restart or a
	// retry. They carry no secrets. nil drops them.
	Notify    func(msg string)
	UserAgent string
	// Proxy chooses the proxy of a request. nil follows the HTTP_PROXY,
	// HTTPS_PROXY and NO_PROXY variables.
	Proxy func(*http.Request) (*url.URL, error)
	// StallTimeout abandons a connection that sends nothing this long. Zero
	// means a minute.
	StallTimeout time.Duration
	// Sleep waits between attempts and Now is the clock. Tests replace them.
	Sleep func(ctx context.Context, d time.Duration) error
	Now   func() time.Time
}

// Manager fetches files over HTTP. It is safe for use by several goroutines and
// processes sharing one directory.
type Manager struct {
	dir       string
	progress  ui.Progress
	notify    func(string)
	userAgent string
	proxy     func(*http.Request) (*url.URL, error)
	stall     time.Duration
	sleep     func(context.Context, time.Duration) error
	now       func() time.Time
}

// New returns a Manager. It reads and writes nothing.
func New(o Options) *Manager {
	m := &Manager{
		dir: o.Dir, progress: o.Progress, notify: o.Notify, userAgent: o.UserAgent,
		proxy: o.Proxy, stall: o.StallTimeout, sleep: o.Sleep, now: o.Now,
	}
	if m.progress == nil {
		m.progress = ui.Discard
	}
	if m.userAgent == "" {
		m.userAgent = "vgo"
	}
	if m.proxy == nil {
		m.proxy = http.ProxyFromEnvironment
	}
	if m.stall <= 0 {
		m.stall = defaultStall
	}
	if m.sleep == nil {
		m.sleep = sleep
	}
	if m.now == nil {
		m.now = time.Now
	}
	return m
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait: %w", ctx.Err())
	}
}

func (m *Manager) say(t *target, msg string) {
	if m.notify == nil {
		return
	}
	if t != nil {
		msg = t.scrub(msg)
	}
	m.notify(msg)
}

// fetch is the state of one Fetch across its attempts.
type fetch struct {
	m       *Manager
	t       *target
	files   files
	task    ui.Task // nil until data is expected
	resumed bool
	result  Result
}

// Fetch downloads req.URL into the directory and returns the checked file. An
// earlier partial file of the same URL is continued when the server allows it.
// The file stays until Remove; partial files and forgotten ones are deleted
// after seven days.
func (m *Manager) Fetch(ctx context.Context, req Request) (Result, error) {
	t, err := prepare(req)
	if err != nil {
		return Result{}, err
	}
	client, err := m.client(t, false)
	if err != nil {
		return Result{}, err
	}
	defer client.CloseIdleConnections()
	if err = os.MkdirAll(m.dir, 0o700); err != nil {
		return Result{}, m.storage(err)
	}
	f := &fetch{m: m, t: t, files: m.files(t.id)}
	lock, err := m.lock(ctx, t, f.files)
	if err != nil {
		return Result{}, err
	}
	// The lock file is only closed; a failure to do so changes nothing.
	defer func() { _ = lock.Close() }()
	m.sweep(t.id)

	if err = f.discardOld(); err != nil {
		return Result{}, err
	}
	done, err := f.reuseChecked()
	if err != nil || done {
		return f.result, err
	}
	err = m.retry(ctx, t, func() error { return f.attempt(ctx, client) })
	if f.task != nil {
		f.task.Finish(err)
	}
	if err != nil {
		return Result{}, err
	}
	return f.result, nil
}

// discardOld removes a partial file that is stale or not wanted.
func (f *fetch) discardOld() error {
	if f.t.req.Restart {
		return f.m.storage(f.files.removeAll())
	}
	info, err := os.Stat(f.files.part)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return f.m.storage(err)
	}
	if f.m.now().Sub(info.ModTime()) > maxAge {
		f.m.say(f.t, "Starting the download again: the partial file is older than 7 days.")
		return f.m.storage(f.files.removePartial())
	}
	return nil
}

// reuseChecked returns a finished file that matches the checksum.
func (f *fetch) reuseChecked() (bool, error) {
	if !f.t.sum.set() {
		return false, nil
	}
	info, err := os.Stat(f.files.final)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, f.m.storage(err)
	}
	actual, err := f.t.sum.of(f.files.final)
	if err != nil {
		return false, f.m.storage(err)
	}
	if actual != f.t.sum.value {
		return false, f.m.storage(remove(f.files.final))
	}
	return true, f.reuse(info.Size())
}

// reuse makes the finished file the result.
func (f *fetch) reuse(size int64) error {
	now := f.m.now()
	// A fresh time keeps the file from being swept while the caller reads it.
	if err := os.Chtimes(f.files.final, now, now); err != nil {
		return f.m.storage(err)
	}
	f.result = Result{Path: f.files.final, Size: size}
	return nil
}

// partial returns the metadata and size of a partial file that can be continued,
// and deletes one that cannot.
func (f *fetch) partial() (meta metadata, have int64, err error) {
	info, err := os.Stat(f.files.part)
	if errors.Is(err, fs.ErrNotExist) {
		return metadata{}, 0, nil
	}
	if err != nil {
		return metadata{}, 0, f.m.storage(err)
	}
	meta, ok := f.files.readMeta()
	reason := ""
	switch {
	case info.Size() == 0:
		return meta, 0, f.m.storage(f.files.removePartial())
	case !ok:
		reason = "its details are missing"
	case f.t.sum.set() && meta.Checksum != "" &&
		(meta.Checksum != f.t.sum.value || meta.ChecksumType != f.t.sum.kind):
		reason = "the expected checksum has changed"
	case meta.validator() == "" && !f.t.sum.set():
		reason = "there is no way to tell whether the file on the server has changed"
	default:
		return meta, info.Size(), nil
	}
	return metadata{}, 0, f.restart(reason)
}

// restart drops the partial file and says why.
func (f *fetch) restart(reason string) error {
	f.m.say(f.t, "Starting the download again: "+reason+".")
	f.resumed = false
	return f.m.storage(f.files.removePartial())
}

// attempt makes one request and stores what it brings.
func (f *fetch) attempt(ctx context.Context, client *http.Client) error {
	meta, have, err := f.partial()
	if err != nil {
		return err
	}
	// Everything arrived earlier but the file was not checked yet.
	if have > 0 && f.t.sum.set() && meta.Size == have {
		actual, sumErr := f.t.sum.of(f.files.part)
		if sumErr != nil {
			return f.m.storage(sumErr)
		}
		if actual == f.t.sum.value {
			f.resumed = true
			return f.finish(meta, have)
		}
		if err = f.restart("the partial file does not match the checksum"); err != nil {
			return err
		}
		have = 0
	}

	extra := http.Header{}
	var finished metadata
	switch {
	case have > 0:
		extra.Set("Range", "bytes="+strconv.FormatInt(have, 10)+"-")
		if v := meta.validator(); v != "" {
			extra.Set("If-Range", v)
		}
	case !f.t.sum.set():
		// Without a checksum, only the server can say that a finished file is
		// still current.
		if old, ok := f.files.readMeta(); ok && old.Complete && old.strongETag() != "" && f.files.finalSize() == old.Size {
			finished = old
			extra.Set("If-None-Match", old.ETag)
		}
	}

	again := false
	err = f.m.exchange(ctx, client, f.t, extra, func(resp *http.Response, body io.Reader) error {
		switch {
		case resp.StatusCode == http.StatusNotModified && finished.Complete:
			return f.reuse(finished.Size)

		case resp.StatusCode == http.StatusOK:
			if have > 0 {
				reason := "the server did not continue it"
				if meta.changed(resp.Header) {
					reason = "the file on the server has changed"
				}
				if restartErr := f.restart(reason); restartErr != nil {
					return restartErr
				}
			}
			meta = f.newMeta(resp)
			return f.store(meta, 0, body)

		case resp.StatusCode == http.StatusPartialContent && have > 0:
			start, total, ok := contentRange(resp.Header.Get("Content-Range"))
			etag := resp.Header.Get("ETag")
			switch {
			case etag != "" && meta.ETag != "" && etag != meta.ETag,
				meta.Size > 0 && total > 0 && total != meta.Size:
				again = true
				return f.restart("the file on the server has changed")
			case !ok || start != have:
				again = true
				return f.restart("the server sent a different part of the file")
			}
			f.resumed = true
			if total > 0 {
				meta.Size = total
			}
			return f.store(meta, have, body)

		case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && have > 0:
			_, total, ok := contentRange(resp.Header.Get("Content-Range"))
			if ok && total == have && (f.t.sum.set() || meta.same(resp.Header)) {
				f.resumed = true
				return f.finish(meta, have)
			}
			again = true
			return f.restart("the server cannot continue it")

		default:
			return f.m.statusError(resp)
		}
	})
	if err != nil || !again {
		return err
	}
	// The partial file is gone, so this cannot ask for a range again.
	return f.attempt(ctx, client)
}

func (f *fetch) newMeta(resp *http.Response) metadata {
	return metadata{
		Version:         metaVersion,
		URL:             f.t.shown,
		Label:           f.t.label,
		ETag:            resp.Header.Get("ETag"),
		LastModified:    resp.Header.Get("Last-Modified"),
		Size:            max(resp.ContentLength, 0),
		ChecksumType:    f.t.sum.kind,
		Checksum:        f.t.sum.value,
		TLS:             f.t.req.TLS,
		LocationTrusted: f.t.req.LocationTrusted,
		NotResumable:    f.t.private,
	}
}

// store writes body after the first have bytes of the partial file and finishes
// the download when all of it has arrived.
func (f *fetch) store(meta metadata, have int64, body io.Reader) error {
	// The metadata goes first: a part file without it is thrown away, while old
	// metadata next to new data would splice two files together.
	if err := f.files.writeMeta(meta); err != nil {
		return f.m.storage(err)
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if have > 0 {
		flags = os.O_WRONLY | os.O_APPEND
	}
	part, err := os.OpenFile(f.files.part, flags, 0o600)
	if err != nil {
		return f.m.storage(err)
	}
	if f.task == nil {
		f.task = f.m.progress.Start(f.t.label, meta.Size, ui.Bytes)
	}
	f.task.Set(have)

	n, readErr, writeErr := copyCounting(part, body, f.task)
	have += n
	if writeErr == nil && readErr == nil {
		writeErr = part.Sync()
	}
	writeErr = errors.Join(writeErr, part.Close())
	switch {
	case writeErr != nil:
		return f.m.storage(writeErr)
	case readErr != nil:
		return f.t.networkError(readErr)
	case meta.Size > 0 && have < meta.Size:
		return &retryable{err: fmt.Errorf("the connection ended after %d of %d bytes", have, meta.Size)}
	case meta.Size > 0 && have > meta.Size:
		if err := f.files.removePartial(); err != nil {
			return f.m.storage(err)
		}
		return fmt.Errorf("the server sent %d bytes, more than the %d it announced", have, meta.Size)
	}
	return f.finish(meta, have)
}

func copyCounting(dst io.Writer, src io.Reader, task ui.Task) (n int64, readErr, writeErr error) {
	buf := make([]byte, copyBuffer)
	for {
		read, err := src.Read(buf)
		if read > 0 {
			written, werr := dst.Write(buf[:read])
			n += int64(written)
			task.Add(int64(written))
			if werr != nil {
				return n, nil, fmt.Errorf("write: %w", werr)
			}
		}
		if errors.Is(err, io.EOF) {
			return n, nil, nil
		}
		if err != nil {
			return n, fmt.Errorf("read the answer: %w", err), nil
		}
	}
}

// finish checks the whole partial file and gives it its final name.
func (f *fetch) finish(meta metadata, size int64) error {
	if f.t.sum.set() {
		actual, err := f.t.sum.of(f.files.part)
		if err != nil {
			return f.m.storage(err)
		}
		if actual != f.t.sum.value {
			if err := f.files.removePartial(); err != nil {
				return f.m.storage(err)
			}
			return ErrChecksum.With("source", f.t.shown).With("type", f.t.sum.kind).
				With("expected_checksum", f.t.sum.value).With("actual_checksum", actual)
		}
	}
	if err := rename(f.files.part, f.files.final); err != nil {
		return f.m.storage(err)
	}
	meta.Size, meta.Complete = size, true
	if err := f.files.writeMeta(meta); err != nil {
		return f.m.storage(err)
	}
	f.result = Result{Path: f.files.final, Size: size, Resumed: f.resumed}
	return nil
}

// contentRange parses "bytes 10-19/20", "bytes 10-19/*" or "bytes */20". An
// unknown start or total is -1. The numbers are plain digits, and a range
// must end where it can: start <= end < total. The header comes from the
// server, so anything else is refused.
func contentRange(value string) (start, total int64, ok bool) {
	rest, found := strings.CutPrefix(value, "bytes ")
	span, size, slash := strings.Cut(rest, "/")
	if !found || !slash {
		return -1, -1, false
	}
	start, total = -1, -1
	if size != "*" {
		if total, ok = digits(size); !ok {
			return -1, -1, false
		}
	}
	if span != "*" {
		first, last, dash := strings.Cut(span, "-")
		end, okEnd := digits(last)
		if start, ok = digits(first); !dash || !ok || !okEnd || end < start ||
			(total >= 0 && end >= total) {
			return -1, -1, false
		}
	}
	return start, total, true
}

// digits reads a number of plain digits, without a sign or a leading zero.
func digits(s string) (int64, bool) {
	if s == "" || strings.Trim(s, "0123456789") != "" || (len(s) > 1 && s[0] == '0') {
		return -1, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// Get fetches a small document, such as a box catalog, into memory. A body over
// limit bytes is an error. finalURL is where the body came from after redirects,
// without credentials in the user part; it may hold secrets in its query, so it
// must be masked before it is shown.
func (m *Manager) Get(ctx context.Context, req Request, limit int64) (body []byte, header http.Header, finalURL string, err error) {
	t, err := prepare(req)
	if err != nil {
		return nil, nil, "", err
	}
	if limit <= 0 {
		return nil, nil, "", ErrBadRequest.With("url", t.shown).With("reason", "no size limit was given")
	}
	client, err := m.client(t, true)
	if err != nil {
		return nil, nil, "", err
	}
	defer client.CloseIdleConnections()
	tooLarge := ErrTooLarge.With("url", t.shown).With("limit", limit)

	err = m.retry(ctx, t, func() error {
		return m.exchange(ctx, client, t, nil, func(resp *http.Response, r io.Reader) error {
			if resp.StatusCode != http.StatusOK {
				return m.statusError(resp)
			}
			if resp.ContentLength > limit {
				return tooLarge
			}
			// One byte more than the limit shows that there is more.
			data, readErr := io.ReadAll(io.LimitReader(r, min(limit, 1<<62)+1))
			if readErr != nil {
				return t.networkError(readErr)
			}
			if int64(len(data)) > limit {
				return tooLarge
			}
			final := *resp.Request.URL
			final.User = nil
			body, header, finalURL = data, resp.Header, final.String()
			return nil
		})
	})
	if err != nil {
		return nil, nil, "", err
	}
	if t.sum.set() {
		h := t.sum.new()
		_, _ = h.Write(body) // hash writes never fail
		if actual := fmt.Sprintf("%x", h.Sum(nil)); actual != t.sum.value {
			return nil, nil, "", ErrChecksum.With("source", t.shown).With("type", t.sum.kind).
				With("expected_checksum", t.sum.value).With("actual_checksum", actual)
		}
	}
	return body, header, finalURL, nil
}

func (m *Manager) storage(err error) error {
	if err == nil {
		return nil
	}
	return ErrStorage.With("path", m.dir).Wrap(err)
}

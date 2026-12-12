package download

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/ui"
)

var (
	content = bytes.Repeat([]byte("0123456789abcdef"), 4096)
	other   = bytes.Repeat([]byte("fedcba9876543210"), 4096)
)

func digest(data []byte) Checksum {
	sum := sha256.Sum256(data)
	return Checksum{Type: "sha256", Value: hex.EncodeToString(sum[:])}
}

// files is a server that serves one file with ranges, and misbehaves on demand.
type server struct {
	*httptest.Server

	mu       sync.Mutex
	body     []byte
	etag     string
	requests []http.Header
	cut      int  // drop the connection after this many bytes, once per cuts
	cuts     int  // how many answers to cut short
	noRange  bool // always answer with the whole file
	status   []int
	after    string // Retry-After of those statuses
	instead  http.HandlerFunc
}

func newServer(t *testing.T) *server {
	t.Helper()
	s := &server{body: content, etag: `"v1"`}
	s.Server = httptest.NewServer(s)
	t.Cleanup(s.Close)
	return s
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if instead := s.instead; instead != nil {
		s.mu.Unlock()
		instead(w, r)
		return
	}
	s.requests = append(s.requests, r.Header.Clone())
	body, etag := s.body, s.etag
	status := 0
	if len(s.status) > 0 {
		status, s.status = s.status[0], s.status[1:]
	}
	cut := -1
	if s.cuts > 0 && status == 0 {
		s.cuts--
		cut = s.cut
	}
	noRange, after := s.noRange, s.after
	s.mu.Unlock()

	if status != 0 {
		if after != "" {
			w.Header().Set("Retry-After", after)
		}
		w.WriteHeader(status)
		return
	}
	if etag != "" {
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	start := 0
	ifRange := r.Header.Get("If-Range")
	if spec, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes="); ok && !noRange &&
		(ifRange == "" || ifRange == etag) {
		start, _ = strconv.Atoi(strings.TrimSuffix(spec, "-"))
		if start >= len(body) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(body)))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(body)-1, len(body)))
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)-start))
	if start > 0 {
		w.WriteHeader(http.StatusPartialContent)
	}
	if cut >= 0 {
		_, _ = w.Write(body[start : start+cut])
		_ = http.NewResponseController(w).Flush()
		panic(http.ErrAbortHandler)
	}
	_, _ = w.Write(body[start:])
}

func (s *server) set(change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change()
}

func (s *server) seen() []http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func (s *server) last() http.Header {
	all := s.seen()
	return all[len(all)-1]
}

// recorder keeps what the manager says, waits for and reports.
type recorder struct {
	mu     sync.Mutex
	notes  []string
	waits  []time.Duration
	total  int64
	done   int64
	ended  []error
	offset time.Duration
}

func (r *recorder) Start(_ string, total int64, _ ui.Unit) ui.Task {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.total = total
	return r
}

func (r *recorder) Add(n int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done += n
}

func (r *recorder) Describe(string) {}

func (r *recorder) Set(n int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done = n
}

func (r *recorder) Finish(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ended = append(r.ended, err)
}

func (r *recorder) said() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.notes, "\n")
}

// tempDir is t.TempDir for directories that get files. A virus scanner can hold
// a deleted file for a moment on Windows, which makes the plain cleanup fail
// with "directory not empty".
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "vgo-download-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var err error
		for range 100 {
			if err = os.RemoveAll(dir); err == nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Error(err)
	})
	return dir
}

func newManager(dir string, change ...func(*Options)) (*Manager, *recorder) {
	r := &recorder{}
	o := Options{
		Dir:      dir,
		Progress: r,
		Notify: func(msg string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.notes = append(r.notes, msg)
		},
		Sleep: func(ctx context.Context, d time.Duration) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.waits = append(r.waits, d)
			return ctx.Err()
		},
		Now: func() time.Time {
			r.mu.Lock()
			defer r.mu.Unlock()
			return time.Now().Add(r.offset)
		},
	}
	for _, c := range change {
		c(&o)
	}
	return New(o), r
}

func mustFetch(t *testing.T, m *Manager, req Request) Result {
	t.Helper()
	result, err := m.Fetch(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func wantFile(t *testing.T, r Result, want []byte) {
	t.Helper()
	got, err := os.ReadFile(r.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("file has %d bytes that differ from the %d expected", len(got), len(want))
	}
	if r.Size != int64(len(want)) {
		t.Fatalf("size = %d, want %d", r.Size, len(want))
	}
}

func wantError(t *testing.T, err error, target *apperr.Error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("error = %v, want code %s", err, target.Code)
	}
}

// interrupted leaves a partial file of n bytes of the server's file behind.
func interrupted(t *testing.T, m *Manager, s *server, req Request, n int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sent := make(chan struct{})
	release := make(chan struct{})
	s.mu.Lock()
	body, etag := s.body, s.etag
	s.instead = func(w http.ResponseWriter, _ *http.Request) {
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body[:n])
		_ = http.NewResponseController(w).Flush()
		close(sent)
		<-release
	}
	s.mu.Unlock()
	part := m.files(mustTarget(t, req).id).part
	go func() {
		<-sent
		for {
			if info, err := os.Stat(part); err == nil && info.Size() == int64(n) {
				break
			}
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	_, err := m.Fetch(ctx, req)
	close(release)
	s.set(func() { s.instead = nil })
	wantError(t, err, ErrInterrupted)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v does not wrap the cancellation", err)
	}
}

func mustTarget(t *testing.T, req Request) *target {
	t.Helper()
	tg, err := prepare(req)
	if err != nil {
		t.Fatal(err)
	}
	return tg
}

func TestFetch(t *testing.T) {
	s := newServer(t)
	m, r := newManager(filepath.Join(tempDir(t), "tmp"))
	got := mustFetch(t, m, Request{URL: s.URL + "/box", Checksum: digest(content)})
	wantFile(t, got, content)
	if got.Resumed {
		t.Error("a fresh download says it was resumed")
	}
	if r.total != int64(len(content)) || r.done != int64(len(content)) || len(r.ended) != 1 || r.ended[0] != nil {
		t.Errorf("progress total %d done %d ended %v", r.total, r.done, r.ended)
	}
	if list, err := m.List(); err != nil || len(list) != 0 {
		t.Errorf("list = %v, %v", list, err)
	}
	if err := m.Remove(got); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{got.Path, got.Path + ".json"} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there", path)
		}
	}
}

func TestRemoveOnlyOwnFiles(t *testing.T) {
	m, _ := newManager(tempDir(t))
	outside := filepath.Join(t.TempDir(), "dl-0123456789abcdef")
	for _, path := range []string{outside, filepath.Join(m.dir, "keep.txt"), filepath.Join(m.dir, "dl-0123456789abcdef.json")} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		wantError(t, m.Remove(Result{Path: path}), ErrBadRequest)
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s was deleted", path)
		}
	}
}

func TestDroppedConnectionIsResumed(t *testing.T) {
	s := newServer(t)
	s.cut, s.cuts = 1000, 2
	m, r := newManager(tempDir(t))
	got := mustFetch(t, m, Request{URL: s.URL})
	wantFile(t, got, content)
	if !got.Resumed {
		t.Error("not marked as resumed")
	}
	requests := s.seen()
	if len(requests) != 3 {
		t.Fatalf("%d requests", len(requests))
	}
	for i, want := range []string{"", "bytes=1000-", "bytes=2000-"} {
		if got := requests[i].Get("Range"); got != want {
			t.Errorf("request %d: Range %q, want %q", i, got, want)
		}
	}
	if got := requests[1].Get("If-Range"); got != `"v1"` {
		t.Errorf("If-Range %q", got)
	}
	if len(r.waits) != 2 || r.done != int64(len(content)) {
		t.Errorf("waits %v, done %d", r.waits, r.done)
	}
}

func TestContinuingAPartialFile(t *testing.T) {
	tests := []struct {
		name     string
		etag     string
		checksum bool
		change   func(*server)
		resumed  bool
		notice   string
		rang     string
	}{
		{name: "validator", etag: `"v1"`, resumed: true, rang: "bytes=500-"},
		{name: "checksum only", checksum: true, resumed: true, rang: "bytes=500-"},
		{name: "nothing to check with", notice: "no way to tell"},
		{
			name: "server ignores Range", etag: `"v1"`, rang: "bytes=500-",
			change: func(s *server) { s.noRange = true }, notice: "did not continue it",
		},
		{
			name: "file changed", etag: `"v1"`, rang: "bytes=500-",
			change: func(s *server) { s.body, s.etag = other, `"v2"` }, notice: "has changed",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			s.etag = test.etag
			m, r := newManager(tempDir(t))
			req := Request{URL: s.URL + "/f"}
			if test.checksum {
				req.Checksum = digest(content)
			}
			interrupted(t, m, s, req, 500)
			if test.change != nil {
				s.set(func() { test.change(s) })
			}
			list, err := m.List()
			if err != nil || len(list) != 1 || list[0].Done != 500 || list[0].Size != int64(len(content)) {
				t.Fatalf("list = %+v, %v", list, err)
			}
			got := mustFetch(t, m, req)
			wantFile(t, got, s.body)
			if got.Resumed != test.resumed {
				t.Errorf("resumed = %v", got.Resumed)
			}
			if rang := s.last().Get("Range"); rang != test.rang {
				t.Errorf("Range %q, want %q", rang, test.rang)
			}
			if said := r.said(); test.notice != "" && !strings.Contains(said, test.notice) {
				t.Errorf("said %q", said)
			} else if test.notice == "" && said != "" {
				t.Errorf("said %q", said)
			}
		})
	}
}

func TestPartialDroppedWhenAskedOrChecksumChanges(t *testing.T) {
	s := newServer(t)
	m, r := newManager(tempDir(t))
	req := Request{URL: s.URL, Checksum: digest(other)}
	interrupted(t, m, s, req, 300)
	req.Checksum = digest(content)
	wantFile(t, mustFetch(t, m, req), content)
	if s.last().Get("Range") != "" || !strings.Contains(r.said(), "checksum has changed") {
		t.Errorf("Range %q, said %q", s.last().Get("Range"), r.said())
	}

	req = Request{URL: s.URL + "/again"}
	interrupted(t, m, s, req, 300)
	req.Restart = true
	got := mustFetch(t, m, req)
	if got.Resumed || s.last().Get("Range") != "" {
		t.Errorf("restart was ignored: Range %q", s.last().Get("Range"))
	}
}

func TestBadPartialAnswers(t *testing.T) {
	// A 206 for another part of the file must not be appended.
	s := newServer(t)
	m, r := newManager(tempDir(t))
	req := Request{URL: s.URL}
	interrupted(t, m, s, req, 300)
	s.set(func() {
		s.instead = func(w http.ResponseWriter, q *http.Request) {
			if q.Header.Get("Range") != "" {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(content)-1, len(content)))
				w.WriteHeader(http.StatusPartialContent)
			}
			_, _ = w.Write(content)
		}
	})
	wantFile(t, mustFetch(t, m, req), content)
	if !strings.Contains(r.said(), "different part") {
		t.Errorf("said %q", r.said())
	}
}

func TestCompletePartialFile(t *testing.T) {
	tests := []struct {
		name     string
		checksum bool
		requests int
	}{
		{name: "checked without the server", checksum: true, requests: 0},
		{name: "server says there is no more", requests: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			m, _ := newManager(tempDir(t))
			req := Request{URL: s.URL}
			if test.checksum {
				req.Checksum = digest(content)
			}
			f := m.files(mustTarget(t, req).id)
			if err := os.WriteFile(f.part, content, 0o600); err != nil {
				t.Fatal(err)
			}
			md := metadata{Version: metaVersion, URL: req.URL, ETag: `"v1"`, Size: int64(len(content))}
			if err := f.writeMeta(md); err != nil {
				t.Fatal(err)
			}
			got := mustFetch(t, m, req)
			wantFile(t, got, content)
			if !got.Resumed || len(s.seen()) != test.requests {
				t.Errorf("resumed %v after %d requests", got.Resumed, len(s.seen()))
			}
		})
	}
}

func TestFinishedFileIsReused(t *testing.T) {
	s := newServer(t)
	m, _ := newManager(tempDir(t))

	// With a checksum, the server is not asked again.
	req := Request{URL: s.URL + "/a", Checksum: digest(content)}
	first := mustFetch(t, m, req)
	second := mustFetch(t, m, req)
	if first != second || len(s.seen()) != 1 {
		t.Errorf("%+v then %+v after %d requests", first, second, len(s.seen()))
	}
	// A damaged file is not reused.
	if err := os.WriteFile(first.Path, other, 0o600); err != nil {
		t.Fatal(err)
	}
	wantFile(t, mustFetch(t, m, req), content)
	if len(s.seen()) != 2 {
		t.Errorf("%d requests", len(s.seen()))
	}

	// Without one, the server says whether it is still current.
	req = Request{URL: s.URL + "/b"}
	mustFetch(t, m, req)
	wantFile(t, mustFetch(t, m, req), content)
	if got := s.last().Get("If-None-Match"); got != `"v1"` {
		t.Errorf("If-None-Match %q", got)
	}
	s.set(func() { s.body, s.etag = other, `"v2"` })
	wantFile(t, mustFetch(t, m, req), other)
}

func TestRetries(t *testing.T) {
	tests := []struct {
		name     string
		status   []int
		after    string
		requests int
		fails    int // the status in the error, or 0 for success
		minWait  time.Duration
	}{
		{name: "429 with Retry-After", status: []int{429}, after: "20", requests: 2, minWait: 20 * time.Second},
		{name: "500 then success", status: []int{500, 502}, requests: 3},
		{name: "gives up", status: []int{503, 503, 503, 503, 503, 503}, requests: 5, fails: 503},
		{name: "404 is final", status: []int{404}, requests: 1, fails: 404},
		{name: "403 is final", status: []int{403}, requests: 1, fails: 403},
		{name: "wait too long", status: []int{429}, after: "3600", requests: 1, fails: 429},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			s.status, s.after = slices.Clone(test.status), test.after
			m, r := newManager(tempDir(t))
			got, err := m.Fetch(context.Background(), Request{URL: s.URL})
			if test.fails == 0 {
				if err != nil {
					t.Fatal(err)
				}
				wantFile(t, got, content)
			} else {
				wantError(t, err, ErrDownload)
				status, ok := errors.AsType[*StatusError](err)
				if !ok || status.StatusCode != test.fails {
					t.Fatalf("error %v has no status %d", err, test.fails)
				}
			}
			if len(s.seen()) != test.requests || len(r.waits) != test.requests-1 {
				t.Errorf("%d requests, waits %v", len(s.seen()), r.waits)
			}
			for i, wait := range r.waits {
				base := firstDelay << i
				if wait < max(base/2, test.minWait) || wait > max(base, test.minWait) {
					t.Errorf("wait %d is %s", i, wait)
				}
			}
		})
	}
}

func TestUnreachableServerIsRetried(t *testing.T) {
	s := newServer(t)
	address := s.URL
	s.Close()
	m, r := newManager(tempDir(t))
	_, err := m.Fetch(context.Background(), Request{URL: address})
	wantError(t, err, ErrDownload)
	if len(r.waits) != maxAttempts-1 {
		t.Errorf("waits %v", r.waits)
	}
}

func TestStalledConnection(t *testing.T) {
	release := make(chan struct{})
	var calls sync.Map
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		if _, again := calls.LoadOrStore("seen", true); again {
			_, _ = w.Write(content)
			return
		}
		_, _ = w.Write(content[:10])
		_ = http.NewResponseController(w).Flush()
		<-release
	}))
	t.Cleanup(s.Close)
	t.Cleanup(func() { close(release) })
	m, r := newManager(tempDir(t), func(o *Options) { o.StallTimeout = 200 * time.Millisecond })
	wantFile(t, mustFetch(t, m, Request{URL: s.URL}), content)
	if !strings.Contains(r.said(), "stopped sending") {
		t.Errorf("said %q", r.said())
	}
}

func TestChecksumMismatch(t *testing.T) {
	s := newServer(t)
	m, r := newManager(tempDir(t))
	_, err := m.Fetch(context.Background(), Request{URL: s.URL, Checksum: digest(other)})
	wantError(t, err, ErrChecksum)
	if !strings.Contains(err.Error(), digest(content).Value) {
		t.Errorf("the calculated checksum is missing: %v", err)
	}
	if len(r.ended) != 1 || r.ended[0] == nil || len(s.seen()) != 1 {
		t.Errorf("ended %v after %d requests", r.ended, len(s.seen()))
	}
	left, err := filepath.Glob(filepath.Join(m.dir, "dl-*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range left {
		if !strings.HasSuffix(path, ".lock") {
			t.Errorf("left %s", path)
		}
	}
}

func TestBadRequests(t *testing.T) {
	m, _ := newManager(filepath.Join(tempDir(t), "tmp"))
	tests := []struct {
		name string
		req  Request
		want *apperr.Error
	}{
		{"file", Request{URL: "file:///etc/passwd"}, ErrBadRequest},
		{"ftp", Request{URL: "ftp://host/f"}, ErrBadRequest},
		{"path", Request{URL: `C:\boxes\a.box`}, ErrBadRequest},
		{"no host", Request{URL: "http:///f"}, ErrBadRequest},
		{"no slashes", Request{URL: "alice:hunter2@host/f"}, ErrBadRequest},
		{"unparsable", Request{URL: "http://alice:hunter2@ho st/"}, ErrBadRequest},
		{"kind", Request{URL: "http://h/f", Checksum: Checksum{Type: "crc32", Value: "00"}}, ErrChecksumType},
		{"length", Request{URL: "http://h/f", Checksum: Checksum{Type: "sha1", Value: "abcd"}}, ErrBadRequest},
		{"no value", Request{URL: "http://h/f", Checksum: Checksum{Type: "md5"}}, ErrBadRequest},
		{"no type", Request{URL: "http://h/f", Checksum: Checksum{Value: "abcd"}}, ErrChecksumType},
		{"range", Request{URL: "http://h/f", Header: http.Header{"range": {"bytes=1-"}}}, ErrBadRequest},
		{"twice", Request{URL: "http://a:b@h/f", Header: http.Header{"Authorization": {"x"}}}, ErrBadRequest},
		{"ca file", Request{URL: "http://h/f", TLS: TLS{CACert: "missing.pem"}}, ErrBadRequest},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := m.Fetch(context.Background(), test.req)
			wantError(t, err, test.want)
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("the password is shown: %v", err)
			}
		})
	}
	if _, err := os.Stat(m.dir); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused request created the directory")
	}
}

// secrets must not reach the metadata, messages or errors.
func TestCredentialsAreNotSaved(t *testing.T) {
	tests := []struct {
		name, user, query string
		header            http.Header
	}{
		{name: "userinfo", user: "alice:hunter2"},
		{name: "query", query: "?access_token=hunter2"},
		{name: "header", header: http.Header{"X-Api-Key": {"hunter2"}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			m, r := newManager(tempDir(t))
			address := s.URL + "/f" + test.query
			if test.user != "" {
				address = strings.Replace(address, "://", "://"+test.user+"@", 1)
			}
			req := Request{URL: address, Header: test.header}
			interrupted(t, m, s, req, 100)

			saved, err := os.ReadFile(m.files(mustTarget(t, req).id).meta)
			if err != nil {
				t.Fatal(err)
			}
			list, err := m.List()
			if err != nil || len(list) != 1 {
				t.Fatalf("list = %v, %v", list, err)
			}
			_, err = m.Resume(context.Background(), "")
			wantError(t, err, ErrNotResumable)
			s.set(func() { s.status = []int{404} })
			_, failed := m.Fetch(context.Background(), req)
			wantError(t, failed, ErrDownload)
			for _, text := range []string{string(saved), list[0].URL, list[0].NotResumable, err.Error(), failed.Error(), r.said()} {
				if strings.Contains(text, "hunter2") || strings.Contains(text, "YWxpY2U6aHVudGVyMg") {
					t.Errorf("secret in %q", text)
				}
			}
			// The same request still continues the partial file.
			got := mustFetch(t, m, req)
			if !got.Resumed {
				t.Error("not resumed")
			}
			if test.user != "" && s.last().Get("Authorization") != "Basic YWxpY2U6aHVudGVyMg==" {
				t.Errorf("Authorization %q", s.last().Get("Authorization"))
			}
		})
	}
}

func TestRedirectCredentials(t *testing.T) {
	end := newServer(t)
	tests := []struct {
		name      string
		sameHost  bool
		trusted   bool
		forwarded bool
	}{
		{name: "another host", forwarded: false},
		{name: "another host, trusted", trusted: true, forwarded: true},
		{name: "same host", sameHost: true, forwarded: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var arrived http.Header
			start := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/there":
					arrived = r.Header.Clone()
					_, _ = w.Write(content)
				case test.sameHost:
					http.Redirect(w, r, "/there", http.StatusFound)
				default:
					http.Redirect(w, r, end.URL, http.StatusFound)
				}
			}))
			defer start.Close()
			m, _ := newManager(tempDir(t))
			address := strings.Replace(start.URL, "://", "://alice:hunter2@", 1)
			mustFetch(t, m, Request{
				URL: address, LocationTrusted: test.trusted,
				Header: http.Header{"X-Token": {"t"}, "Accept": {"application/json"}},
			})
			if !test.sameHost {
				arrived = end.last()
			}
			sent := arrived.Get("Authorization") != "" && arrived.Get("X-Token") != ""
			none := arrived.Get("Authorization") == "" && arrived.Get("X-Token") == ""
			if test.forwarded && !sent || !test.forwarded && !none {
				t.Errorf("headers after the redirect: %v", arrived)
			}
			if arrived.Get("Accept") != "application/json" || arrived.Get("Referer") != "" {
				t.Errorf("headers after the redirect: %v", arrived)
			}
		})
	}
}

// caFile writes the certificate of a test server as a PEM file.
func caFile(t *testing.T, s *httptest.Server) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTLS(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(content)
	}))
	defer s.Close()
	ca := caFile(t, s)

	m, r := newManager(tempDir(t))
	_, err := m.Fetch(context.Background(), Request{URL: s.URL})
	wantError(t, err, ErrDownload)
	if len(r.waits) != 0 {
		t.Error("a bad certificate was retried")
	}
	for _, options := range []TLS{{Insecure: true}, {CACert: ca}, {CAPath: filepath.Dir(ca)}} {
		m, _ := newManager(tempDir(t))
		wantFile(t, mustFetch(t, m, Request{URL: s.URL, TLS: options}), content)
	}
	for _, options := range []TLS{{CAPath: t.TempDir()}, {ClientCert: ca}} {
		_, err := m.Fetch(context.Background(), Request{URL: s.URL, TLS: options})
		wantError(t, err, ErrBadRequest)
	}
}

func TestNoCredentialsFromHTTPSToHTTP(t *testing.T) {
	plain := newServer(t)
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL, http.StatusFound)
	}))
	defer secure.Close()
	ca := TLS{CACert: caFile(t, secure)}
	address := strings.Replace(secure.URL, "://", "://alice:hunter2@", 1)

	m, _ := newManager(tempDir(t))
	_, err := m.Fetch(context.Background(), Request{URL: address, TLS: ca, LocationTrusted: true})
	wantError(t, err, ErrDownload)
	if len(plain.seen()) != 0 || !strings.Contains(err.Error(), "https to http") {
		t.Fatalf("%d requests reached the plain server: %v", len(plain.seen()), err)
	}
	// Without trust the credentials are dropped, so it may be followed.
	mustFetch(t, m, Request{URL: address, TLS: ca})
	if got := plain.last().Get("Authorization"); got != "" {
		t.Errorf("Authorization %q", got)
	}
}

func TestRedirectLimits(t *testing.T) {
	for name, target := range map[string]string{"loop": "/", "file": "file:///etc/passwd"} {
		t.Run(name, func(t *testing.T) {
			s := httptest.NewServer(http.RedirectHandler(target, http.StatusFound))
			defer s.Close()
			m, r := newManager(tempDir(t))
			_, err := m.Fetch(context.Background(), Request{URL: s.URL})
			wantError(t, err, ErrDownload)
			if len(r.waits) != 0 {
				t.Errorf("retried: %v", err)
			}
		})
	}
}

func TestProxy(t *testing.T) {
	proxy := newServer(t)
	address, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := newManager(tempDir(t), func(o *Options) { o.Proxy = http.ProxyURL(address) })
	wantFile(t, mustFetch(t, m, Request{URL: "http://nowhere.invalid/f"}), content)
}

func TestConcurrentFetches(t *testing.T) {
	for _, checksum := range []bool{true, false} {
		t.Run(fmt.Sprint("checksum ", checksum), func(t *testing.T) {
			var full, conditional int
			var mu sync.Mutex
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("ETag", `"v1"`)
				if r.Header.Get("If-None-Match") != "" {
					conditional++
					w.WriteHeader(http.StatusNotModified)
					return
				}
				full++
				time.Sleep(50 * time.Millisecond)
				_, _ = w.Write(content)
			}))
			defer s.Close()
			dir := tempDir(t)
			req := Request{URL: s.URL}
			if checksum {
				req.Checksum = digest(content)
			}
			var wg sync.WaitGroup
			results := make([]Result, 2)
			failures := make([]error, 2)
			for i := range results {
				m, _ := newManager(dir)
				wg.Go(func() { results[i], failures[i] = m.Fetch(context.Background(), req) })
			}
			wg.Wait()
			for i := range results {
				if failures[i] != nil {
					t.Fatal(failures[i])
				}
				wantFile(t, results[i], content)
			}
			if full != 1 || checksum == (conditional == 1) {
				t.Errorf("%d downloads, %d conditional requests", full, conditional)
			}
		})
	}
}

func TestResume(t *testing.T) {
	s := newServer(t)
	m, r := newManager(tempDir(t))

	_, err := m.Resume(context.Background(), "")
	wantError(t, err, ErrNotFound)

	old := Request{URL: s.URL + "/old"}
	interrupted(t, m, s, old, 100)
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(m.files(mustTarget(t, old).id).part, past, past); err != nil {
		t.Fatal(err)
	}
	latest := Request{URL: s.URL + "/new", Checksum: digest(content)}
	interrupted(t, m, s, latest, 200)

	list, err := m.List()
	if err != nil || len(list) != 2 || list[0].Done != 200 || list[1].Done != 100 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	got, err := m.Resume(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	wantFile(t, got, content)
	if !got.Resumed || s.last().Get("Range") != "bytes=200-" {
		t.Errorf("resumed %v with Range %q", got.Resumed, s.last().Get("Range"))
	}
	got, err = m.Resume(context.Background(), list[1].ID[:6])
	if err != nil {
		t.Fatal(err)
	}
	if s.last().Get("Range") != "bytes=100-" || !got.Resumed {
		t.Errorf("Range %q", s.last().Get("Range"))
	}
	_, err = m.Resume(context.Background(), "zzz")
	wantError(t, err, ErrNotFound)
	if r.said() != "" {
		t.Errorf("said %q", r.said())
	}
}

func TestCleanAndAge(t *testing.T) {
	s := newServer(t)
	dir := tempDir(t)
	m, r := newManager(dir)
	foreign := filepath.Join(dir, "dl-notours")
	if err := os.WriteFile(foreign, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := Request{URL: s.URL + "/old"}
	interrupted(t, m, s, old, 100)
	f := m.files(mustTarget(t, old).id)

	if done, err := m.Clean(time.Hour); err != nil || done.Removed != 0 {
		t.Fatalf("young file: %+v, %v", done, err)
	}

	// A download in use survives.
	held, err := m.lock(context.Background(), mustTarget(t, old), f)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := m.List(); err != nil || len(list) != 1 || !list[0].Active {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if done, err := m.Clean(0); err != nil || done.Busy != 1 || done.Removed != 0 {
		t.Fatalf("busy: %+v, %v", done, err)
	}
	wantError(t, m.Remove(Result{Path: f.final}), ErrInUse)
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}

	// Eight days on, using the manager drops it.
	r.mu.Lock()
	r.offset = 8 * 24 * time.Hour
	r.mu.Unlock()
	mustFetch(t, m, Request{URL: s.URL + "/other"})
	if _, err := os.Stat(f.part); !errors.Is(err, os.ErrNotExist) {
		t.Error("the old partial file is still there")
	}

	// Its own old partial file is not continued either.
	r.mu.Lock()
	r.offset = 0
	r.mu.Unlock()
	interrupted(t, m, s, old, 100)
	r.mu.Lock()
	r.offset = 8 * 24 * time.Hour
	r.mu.Unlock()
	if got := mustFetch(t, m, old); got.Resumed || !strings.Contains(r.said(), "older than 7 days") {
		t.Errorf("resumed %v, said %q", got.Resumed, r.said())
	}

	// The other download was swept by that fetch, so one is left.
	done, err := m.Clean(0)
	if err != nil || done.Removed != 1 || done.Bytes <= int64(len(content)) {
		t.Fatalf("clean: %+v, %v", done, err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Error("a file that is not ours was deleted")
	}
}

func TestGet(t *testing.T) {
	s := newServer(t)
	s.body = []byte(`{"name":"a/b"}`)
	m, r := newManager(filepath.Join(tempDir(t), "tmp"))

	s.set(func() { s.status = []int{500} })
	body, header, final, err := m.Get(context.Background(), Request{URL: s.URL + "/meta", Checksum: digest(s.body)}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, s.body) || header.Get("ETag") != `"v1"` || final != s.URL+"/meta" || len(r.waits) != 1 {
		t.Errorf("%s %v %s %v", body, header, final, r.waits)
	}
	_, _, _, err = m.Get(context.Background(), Request{URL: s.URL}, 5)
	wantError(t, err, ErrTooLarge)
	_, _, _, err = m.Get(context.Background(), Request{URL: s.URL, Checksum: digest(content)}, 100)
	wantError(t, err, ErrChecksum)
	_, _, _, err = m.Get(context.Background(), Request{URL: s.URL}, 0)
	wantError(t, err, ErrBadRequest)
	s.set(func() { s.status = []int{404} })
	_, _, _, err = m.Get(context.Background(), Request{URL: s.URL}, 100)
	wantError(t, err, ErrDownload)
	if _, err := os.Stat(m.dir); !errors.Is(err, os.ErrNotExist) {
		t.Error("Get created the directory")
	}
}

// A body without a declared length is still limited, and final URLs follow
// redirects.
func TestGetChunked(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/there", http.StatusMovedPermanently)
			return
		}
		_ = http.NewResponseController(w).Flush()
		_, _ = w.Write(content)
	}))
	defer s.Close()
	m, _ := newManager(tempDir(t))
	_, _, _, err := m.Get(context.Background(), Request{URL: s.URL}, int64(len(content))-1)
	wantError(t, err, ErrTooLarge)
	body, _, final, err := m.Get(context.Background(), Request{URL: s.URL}, int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, content) || final != s.URL+"/there" {
		t.Errorf("%d bytes from %s", len(body), final)
	}
}

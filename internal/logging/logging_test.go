package logging

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/secrets"
)

func fixedNow() time.Time { return time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC) }

func setup(t *testing.T, o Options) (*slog.Logger, io.Closer) {
	t.Helper()
	log, closer, err := Setup(o)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if closer == nil {
		t.Fatal("Setup returned a nil closer")
	}
	return log, closer
}

type lazy string

func (l lazy) LogValue() slog.Value { return slog.StringValue(string(l)) }

func TestLines(t *testing.T) {
	scrubber := &secrets.Scrubber{}
	scrubber.Add("hunter2")
	scrubber.Add("two\nlines")
	scrubber.Add(`q"uo\te`)

	tests := []struct {
		name      string
		timestamp bool
		log       func(*slog.Logger)
		want      string
	}{
		{"default name", false, func(l *slog.Logger) { l.Info("message") },
			" INFO vagrant: message\n"},
		{"logger name", false, func(l *slog.Logger) { l.With(NameKey, "vagrant::cli").Info("message") },
			" INFO vagrant::cli: message\n"},
		{"last name wins", false, func(l *slog.Logger) { l.With(NameKey, "a").With(NameKey, "b").Info("m") },
			" INFO b: m\n"},
		{"empty name is ignored", false, func(l *slog.Logger) { l.With(NameKey, "").Info("m") },
			" INFO vagrant: m\n"},
		{"name on the record", false, func(l *slog.Logger) { l.Info("m", NameKey, "vagrant::box") },
			" INFO vagrant::box: m\n"},
		{"name in an inline group", false, func(l *slog.Logger) { l.Info("m", slog.Group("", NameKey, "x")) },
			" INFO x: m\n"},
		{"timestamp", true, func(l *slog.Logger) { l.With(NameKey, "vagrant::cli").Info("message") },
			"2026-12-12 14:00:00 [ INFO] message\n"},
		{"timestamp with attrs", true, func(l *slog.Logger) { l.Error("boom", "code", 2) },
			"2026-12-12 14:00:00 [ERROR] boom code=2\n"},

		{"every level", false, func(l *slog.Logger) {
			for _, level := range []slog.Level{LevelTrace, slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError, LevelFatal} {
				l.Log(context.Background(), level, "m")
			}
		}, "TRACE vagrant: m\nDEBUG vagrant: m\n INFO vagrant: m\n WARN vagrant: m\nERROR vagrant: m\nFATAL vagrant: m\n"},
		{"between levels", false, func(l *slog.Logger) {
			for _, level := range []slog.Level{-7, -1, 2, 6, 10, 16} {
				l.Log(context.Background(), level, "m")
			}
		}, "TRACE vagrant: m\nDEBUG vagrant: m\n INFO vagrant: m\n WARN vagrant: m\nERROR vagrant: m\nFATAL vagrant: m\n"},

		{"attr kinds", false, func(l *slog.Logger) {
			l.Info("m", "s", "v", "n", 3, "b", true, "d", 2*time.Second,
				"err", errors.New("no such box"), "raw", []byte("abc"), "lazy", lazy("z"))
		}, ` INFO vagrant: m s=v n=3 b=true d=2s err="no such box" raw=abc lazy=z` + "\n"},
		{"quoting", false, func(l *slog.Logger) {
			l.Info("m", "empty", "", "eq", "a=b", "quote", `a"b`, "nl", "a\nb", "a key", 1, "path", `C:\x`)
		}, ` INFO vagrant: m empty="" eq="a=b" quote="a\"b" nl="a\nb" "a key"=1 path=C:\x` + "\n"},
		{"empty attr and group are dropped", false, func(l *slog.Logger) {
			l.Info("m", slog.Attr{}, slog.Group("g"))
		}, " INFO vagrant: m\n"},

		{"with attrs", false, func(l *slog.Logger) { l.With("a", 1).With("b", 2).Info("m", "c", 3) },
			" INFO vagrant: m a=1 b=2 c=3\n"},
		{"with group", false, func(l *slog.Logger) {
			l.With("a", 1).WithGroup("g").With("b", 2).WithGroup("h").Info("m", "c", 3)
		}, " INFO vagrant: m a=1 g.b=2 g.h.c=3\n"},
		{"group value", false, func(l *slog.Logger) {
			l.Info("m", slog.Group("g", "a", 1, slog.Group("h", "b", 2)))
		}, " INFO vagrant: m g.a=1 g.h.b=2\n"},
		{"empty group name", false, func(l *slog.Logger) { l.WithGroup("").Info("m", "a", 1) },
			" INFO vagrant: m a=1\n"},
		{"group without attrs", false, func(l *slog.Logger) { l.WithGroup("g").Info("m") },
			" INFO vagrant: m\n"},
		{"name in a group is an attr", false, func(l *slog.Logger) {
			l.With(NameKey, "vagrant::cli").WithGroup("g").With(NameKey, "x").Info("m")
		}, " INFO vagrant::cli: m g.logger=x\n"},
		{"derived loggers do not share attrs", false, func(l *slog.Logger) {
			base := l.With("a", 1).With("b", 2).With("c", 3)
			left, right := base.With("side", "left"), base.With("side", "right")
			left.Info("m")
			right.Info("m")
			base.Info("m")
		}, " INFO vagrant: m a=1 b=2 c=3 side=left\n" +
			" INFO vagrant: m a=1 b=2 c=3 side=right\n" +
			" INFO vagrant: m a=1 b=2 c=3\n"},

		{"multi-line", false, func(l *slog.Logger) { l.Info("output:\nfirst\n  second\n") },
			" INFO vagrant: output:\nfirst\n  second\n"},
		{"carriage returns", false, func(l *slog.Logger) { l.Info("a\r\nb\rc\r\n", "k", 1) },
			" INFO vagrant: a\nb\nc k=1\n"},

		{"scrubbed message", false, func(l *slog.Logger) { l.Info("password is hunter2") },
			" INFO vagrant: password is *****\n"},
		{"scrubbed URL", false, func(l *slog.Logger) { l.Info("get https://bob:pw@example.com/box") },
			" INFO vagrant: get https://*****@example.com/box\n"},
		{"scrubbed name", false, func(l *slog.Logger) { l.With(NameKey, "hunter2").Info("m") },
			" INFO *****: m\n"},
		{"scrubbed attrs", false, func(l *slog.Logger) {
			l.With("p", "hunter2").WithGroup("hunter2").Info("m", "e", errors.New("bad hunter2"), "raw", []byte("hunter2"))
		}, ` INFO vagrant: m p=***** *****.e="bad *****" *****.raw=*****` + "\n"},
		{"scrubbed before rewriting", false, func(l *slog.Logger) {
			l.Info("two\nlines", "a", "two\nlines", "b", `q"uo\te`)
		}, " INFO vagrant: ***** a=***** b=*****\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			log, _ := setup(t, Options{
				Level: "trace", Timestamp: tt.timestamp, Stderr: &buf, Scrubber: scrubber, Now: fixedNow,
			})
			tt.log(log)
			if got := buf.String(); got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestSecretAddedAfterWith(t *testing.T) {
	var buf bytes.Buffer
	scrubber := &secrets.Scrubber{}
	log, _ := setup(t, Options{Level: "info", Stderr: &buf, Scrubber: scrubber})
	derived := log.With("token", "s3cr3t value")
	scrubber.Add("s3cr3t value")
	derived.Info("m")
	if want := " INFO vagrant: m token=*****\n"; buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}

func TestLevels(t *testing.T) {
	all := []slog.Level{LevelTrace, slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError, LevelFatal}
	tests := []struct {
		level string
		want  slog.Level
	}{
		{"trace", LevelTrace},
		{"TRACE", LevelTrace},
		{"debug", slog.LevelDebug},
		{"Info", slog.LevelInfo},
		{"warn", slog.LevelWarn},
		{"eRRoR", slog.LevelError},
		{"fatal", LevelFatal},
		{"verbose", LevelFatal},
		{"warning", LevelFatal},
	}
	for _, tt := range tests {
		log, _ := setup(t, Options{Level: tt.level, Stderr: io.Discard})
		for _, level := range all {
			if got, want := log.Enabled(context.Background(), level), level >= tt.want; got != want {
				t.Errorf("Level %q: Enabled(%v) = %v, want %v", tt.level, level, got, want)
			}
		}
	}
}

func TestOff(t *testing.T) {
	var buf bytes.Buffer
	path := filepath.Join(t.TempDir(), "dir", "vagrant.log")
	log, closer := setup(t, Options{File: path, Stderr: &buf})
	log.Log(context.Background(), LevelFatal, "m")
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Errorf("wrote %q", buf.String())
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("log directory was touched: %v", err)
	}
}

func TestFile(t *testing.T) {
	var buf bytes.Buffer
	path := filepath.Join(t.TempDir(), "a", "b", "vagrant.log")
	for _, o := range []Options{
		{Level: "info", File: path, Stderr: &buf},
		{Level: "info", File: path, Stderr: &buf, Timestamp: true, Now: fixedNow},
	} {
		log, closer := setup(t, o)
		log.Info("m")
		if err := closer.Close(); err != nil {
			t.Fatal(err)
		}
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := " INFO vagrant: m\n2026-12-12 14:00:00 [ INFO] m\n"; string(got) != want {
		t.Errorf("file = %q, want %q", got, want)
	}
	if buf.Len() != 0 {
		t.Errorf("stderr = %q, want nothing", buf.String())
	}
	if runtime.GOOS == "windows" {
		return // no Unix permission bits
	}
	for p, want := range map[string]fs.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got&^want != 0 {
			t.Errorf("%s: mode %o, want at most %o", p, got, want)
		}
	}
}

func TestFileCannotBeOpened(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct{ name, path string }{
		{"path is a directory", dir},
		{"parent is a file", filepath.Join(blocker, "vagrant.log")},
	}
	for _, tt := range tests {
		log, closer, err := Setup(Options{Level: "info", File: tt.path})
		e, ok := errors.AsType[*apperr.Error](err)
		if !ok {
			t.Errorf("%s: error = %v, want *apperr.Error", tt.name, err)
			continue
		}
		if e.Code != CodeLogFile || e.Cause == nil || e.Data["path"] != tt.path {
			t.Errorf("%s: error = %#v", tt.name, e)
		}
		if log != nil || closer != nil {
			t.Errorf("%s: want no logger and no closer", tt.name)
		}
	}
}

// chunks records each Write separately and is deliberately not safe for
// concurrent use, so the handler must serialise writes.
type chunks []string

func (c *chunks) Write(p []byte) (int, error) {
	*c = append(*c, string(p))
	return len(p), nil
}

func TestConcurrentWrites(t *testing.T) {
	var got chunks
	log, _ := setup(t, Options{Level: "info", Stderr: &got})
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			derived := log.With(NameKey, "vagrant::run")
			for range 20 {
				derived.Info("first\nsecond")
				log.Info("plain")
			}
		})
	}
	wg.Wait()

	if len(got) != 2000 {
		t.Fatalf("%d writes, want 2000", len(got))
	}
	for _, line := range got {
		if line != " INFO vagrant::run: first\nsecond\n" && line != " INFO vagrant: plain\n" {
			t.Fatalf("unexpected write %q", line)
		}
	}
}

func TestDefaultClock(t *testing.T) {
	var buf bytes.Buffer
	log, _ := setup(t, Options{Level: "info", Timestamp: true, Stderr: &buf})
	log.Info("m")
	stamp, rest, ok := strings.Cut(buf.String(), " [")
	if _, err := time.Parse(time.DateTime, stamp); !ok || err != nil || rest != " INFO] m\n" {
		t.Errorf("got %q", buf.String())
	}
}

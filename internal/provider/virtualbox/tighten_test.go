package virtualbox

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/NoobforAl/vgo/internal/platform"
)

func TestTighten(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no mode bits")
	}
	p := &provider{backend: &backend{Options: Options{Platform: platform.Platform{OS: "linux"}}}}
	for mode, want := range map[os.FileMode]os.FileMode{0o644: 0o600, 0o640: 0o600, 0o400: 0o400, 0o600: 0o600} {
		path := filepath.Join(t.TempDir(), "key")
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if err := p.tighten(path); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("a key with mode %o has mode %o, want %o", mode, got, want)
		}
	}
}
